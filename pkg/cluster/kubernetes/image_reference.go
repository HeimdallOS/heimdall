// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package kubernetes

import (
	"fmt"

	"github.com/distribution/reference"
)

// Retag the original name without expanding a short name to a Docker Hub path.
// A digest pins the old content and must not follow the tag to the new release.
func retagImage(image, version string) (string, error) {
	ref, err := reference.Parse(image)
	if err != nil {
		return "", fmt.Errorf("parsing image %q: %w", image, err)
	}

	named, ok := ref.(reference.Named)
	if !ok {
		return "", fmt.Errorf("image %q has no repository", image)
	}

	tagged, err := reference.WithTag(reference.TrimNamed(named), "v"+version)
	if err != nil {
		return "", fmt.Errorf("tagging %q with version %q: %w", image, version, err)
	}

	return tagged.String(), nil
}
