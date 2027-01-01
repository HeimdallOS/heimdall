// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"

	storageapi "github.com/siderolabs/talos/pkg/machinery/api/storage"
)

var wipeMethods = map[string]storageapi.BlockDeviceWipeDescriptor_Method{
	"":       storageapi.BlockDeviceWipeDescriptor_FAST,
	"fast":   storageapi.BlockDeviceWipeDescriptor_FAST,
	"zeroes": storageapi.BlockDeviceWipeDescriptor_ZEROES,
}

// wipeAnswerTimeout bounds how long a create request waits for the wipe. It stays below
// forwardTimeout, so that the control plane which forwarded the request still gets the answer.
var wipeAnswerTimeout = 12 * time.Second

// wipeRun is how long nodeapi waits for a wipe once the request has returned. To overwrite a large
// disk with zeroes takes hours.
const wipeRun = 24 * time.Hour

// createWipe checks a Wipe and, unless it is a dry run, erases the block devices of this node.
func (l *local) createWipe(ctx context.Context, k *kind, body []byte, dryRun bool) (object, error) {
	var wipe Wipe

	if err := decodeAction(k, body, &wipe); err != nil {
		return nil, err
	}

	req, err := validateWipe(k, &wipe)
	if err != nil {
		return nil, err
	}

	spec := wipe.Spec

	if err := l.checkTarget(ctx, k, wipe.Name, spec.NodeName); err != nil {
		return nil, err
	}

	hostname, err := l.hostname(ctx)
	if err != nil {
		return nil, err
	}

	if err := checkConfirmation(k, wipe.Name, spec.ConfirmNodeName, hostname, "the wipe erases the data on its devices"); err != nil {
		return nil, err
	}

	wipe.Labels = map[string]string{NodeLabel: spec.NodeName}
	devices := strings.Join(spec.Devices, ", ")

	if dryRun {
		wipe.Status.Phase = PhaseDryRun
		wipe.Status.Message = fmt.Sprintf("node %s would wipe %s; the devices have not been checked", spec.NodeName, devices)

		return toObject(wipe)
	}

	pending, err := l.startWipe(req)
	if err != nil {
		return nil, apierrors.NewBadRequest(fmt.Sprintf("node %s refused to wipe %s: %s", spec.NodeName, devices, err))
	}

	wipe.Status.Phase = PhaseAccepted

	if pending {
		wipe.Status.Message = fmt.Sprintf("node %s is still wiping %s; the end of the wipe is written to the log of the nodeapi service", spec.NodeName, devices)
	} else {
		wipe.Status.Wiped = spec.Devices
		wipe.Status.Message = fmt.Sprintf("node %s wiped %s", spec.NodeName, devices)
	}

	return toObject(wipe)
}

// startWipe passes the request to machined and waits for its end for wipeAnswerTimeout. machined
// answers when the devices are wiped and doesn't stop if the caller goes away. A longer wipe is
// therefore followed in the background, and pending is true.
func (l *local) startWipe(req *storageapi.BlockDeviceWipeRequest) (pending bool, err error) {
	done := make(chan error, 1)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), wipeRun)
		defer cancel()

		done <- l.machine.WipeBlockDevices(ctx, req)
	}()

	timer := time.NewTimer(wipeAnswerTimeout)
	defer timer.Stop()

	select {
	case err = <-done:
		return false, err
	case <-timer.C:
		go func() {
			if err := <-done; err != nil {
				l.logger.Error("wipe failed after its request returned", zap.Error(err))

				return
			}

			l.logger.Info("wipe completed after its request returned")
		}()

		return true, nil
	}
}

// validateWipe checks the fields of a Wipe and builds the request for machined.
func validateWipe(k *kind, wipe *Wipe) (*storageapi.BlockDeviceWipeRequest, error) {
	spec := wipe.Spec
	errs := checkActionMeta(k, wipe.TypeMeta, &wipe.ObjectMeta, spec.NodeName)
	devicesPath := field.NewPath("spec", "devices")

	if len(spec.Devices) == 0 {
		errs = append(errs, field.Required(devicesPath, "name at least one block device, such as vdb"))
	}

	method, ok := wipeMethods[spec.Method]
	if !ok {
		errs = append(errs, field.NotSupported(field.NewPath("spec", "method"), spec.Method, []string{"fast", "zeroes"}))
	}

	req := &storageapi.BlockDeviceWipeRequest{}

	for i, device := range spec.Devices {
		if device == "" || strings.Contains(device, "/") {
			errs = append(errs, field.Invalid(devicesPath.Index(i), device, "name the block device without /dev/, such as vdb"))
		}

		req.Devices = append(req.Devices, &storageapi.BlockDeviceWipeDescriptor{Device: device, Method: method})
	}

	if len(errs) > 0 {
		return nil, errInvalid(k, wipe.Name, errs)
	}

	return req, nil
}
