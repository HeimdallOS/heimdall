// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
)

// assetsVersion is the version of kube-apiserver. The Kubernetes project builds it and etcd for tests of
// controllers, also for macOS.
const assetsVersion = "v1.38.0"

// assetsSHA512 are the checksums of the archives of assetsVersion.
var assetsSHA512 = map[string]string{
	"darwin/amd64": "ff557edce4d782b0abdff6537c2f236be762ee28c2c7b61c8db45567f16556e5a1d3caaf37769be8c9d23d7d98e29e91d85d7b346d3640f203d9639034cb3083",
	"darwin/arm64": "5b44d798b84c05793e8bf805876dbbe959de8a2ce843b1ff42e6ae1f0dd756d3e41abd84838f94f83d28f1a95f353ac4ad4ac399116abd0ab7308e05a7cbb31b",
	"linux/amd64":  "ee813fab60c2e8bcfbabf09a725f7078738fcacecefb1fb2e2e5a50799631311ee17503830f502033fc345098023c7d492420332898d573667e68417073a17c9",
	"linux/arm64":  "ca9ed43ac0d1d8eac0cb7f88b582c0fcc5580845c6ae64b23dd5a04e20e588950182c902f004a2a23d52e55c2948962f36cd2b898b1ae7c00cd9489c8c8f7721",
}

// assetsDir returns the directory with kube-apiserver and etcd, which it downloads the first time.
func assetsDir(ctx context.Context) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("finding the cache directory: %w", err)
	}

	dir := filepath.Join(cache, "heimdall-mocknode", assetsVersion)

	if _, err = os.Stat(dir); err == nil {
		return dir, nil
	}

	if err = os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", fmt.Errorf("creating the cache directory: %w", err)
	}

	platform := runtime.GOOS + "/" + runtime.GOARCH

	checksum, ok := assetsSHA512[platform]
	if !ok {
		return "", fmt.Errorf("there is no kube-apiserver for %s; name a directory with -assets", platform)
	}

	url := fmt.Sprintf("https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-%s/envtest-%s-%s-%s.tar.gz",
		assetsVersion, assetsVersion, runtime.GOOS, runtime.GOARCH)

	log.Printf("downloading kube-apiserver and etcd to %s", dir)

	archive, err := download(ctx, url)
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", url, err)
	}

	if sum := sha512.Sum512(archive); hex.EncodeToString(sum[:]) != checksum {
		return "", fmt.Errorf("the checksum of %s is wrong", url)
	}

	// the directory gets its name when it is complete
	partial, err := os.MkdirTemp(filepath.Dir(dir), "download")
	if err != nil {
		return "", fmt.Errorf("creating a directory for the download: %w", err)
	}

	defer os.RemoveAll(partial) //nolint:errcheck

	if err = extract(archive, partial); err != nil {
		return "", fmt.Errorf("extracting %s: %w", url, err)
	}

	if err = os.Rename(partial, dir); err != nil {
		return "", fmt.Errorf("saving the download: %w", err)
	}

	return dir, nil
}

func download(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("building the request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sending the request: %w", err)
	}

	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading the answer: %w", err)
	}

	return body, nil
}

// extract writes the programs in the archive to dir, without the directories of the archive.
func extract(archive []byte, dir string) error {
	unzipped, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return fmt.Errorf("reading the archive: %w", err)
	}

	files := tar.NewReader(unzipped)

	for {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("reading the archive: %w", err)
		}

		for _, name := range []string{"kube-apiserver", "etcd"} {
			if path.Base(header.Name) != name {
				continue
			}

			program, err := io.ReadAll(files)
			if err != nil {
				return fmt.Errorf("reading %s: %w", name, err)
			}

			if err = os.WriteFile(filepath.Join(dir, name), program, 0o755); err != nil {
				return fmt.Errorf("writing %s: %w", name, err)
			}
		}
	}
}
