// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/siderolabs/talos/pkg/machinery/api"
	"github.com/siderolabs/talos/pkg/machinery/api/signer"
)

var (
	protoPackageRe = regexp.MustCompile(`^\s*package\s+([\w.]+)\s*;`)
	protoServiceRe = regexp.MustCompile(`^\s*service\s+(\w+)\s*\{`)
	protoRPCRe     = regexp.MustCompile(`^\s*rpc\s+(\w+)\s*\(\s*(stream\s+)?[\w.]+\s*\)\s*returns\s*\(\s*(stream\s+)?[\w.]+\s*\)`)
	protoRPCNameRe = regexp.MustCompile(`^\s*rpc\s+(\w+)`)
)

// collectAPI lists node and external signing interfaces from the retained schemas.
// Dormant upstream definitions and vendored third-party APIs are excluded.
func collectAPI(root string) (services, methods []Item, err error) {
	apiDir := filepath.Join(root, "api")

	err = filepath.WalkDir(apiDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			if d.Name() == "vendor" {
				return filepath.SkipDir
			}

			return nil
		}

		if !strings.HasSuffix(path, ".proto") {
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return fmt.Errorf("resolving %q: %w", path, err)
		}

		s, m, err := parseProto(path, filepath.ToSlash(rel))
		services = append(services, s...)
		methods = append(methods, m...)

		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("walking %s: %w", apiDir, err)
	}

	unserved := func(item Item) bool { return !registeredAPIItem(item) }

	return slices.DeleteFunc(services, unserved), slices.DeleteFunc(methods, unserved), nil
}

// parseProto extracts services and methods from one .proto file with their leading comments.
func parseProto(path, rel string) (services, methods []Item, err error) {
	lines, err := readLines(path)
	if err != nil {
		return nil, nil, err
	}

	var (
		pkg     string
		service string
		comment []string
	)

	for i, line := range lines {
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), "//"); ok {
			comment = append(comment, strings.TrimSpace(text))

			continue
		}

		source := rel + ":" + strconv.Itoa(i+1)
		doc := strings.Join(comment, "\n")
		comment = nil

		if name, ok := submatch(protoPackageRe, line); ok {
			pkg = name
		} else if name, ok := submatch(protoServiceRe, line); ok {
			service = name
			services = append(services, Item{
				ID:         "api." + pkg + "." + service,
				Name:       pkg + "." + service,
				Source:     source,
				Doc:        summary(doc),
				Deprecated: isDeprecated(doc),
			})
		} else if name, ok := submatch(protoRPCNameRe, line); ok {
			signature, body := rpcDeclaration(lines, i)
			methods = append(methods, Item{
				ID:         "api." + pkg + "." + service + "." + name,
				Name:       service + "." + name,
				Source:     source,
				Doc:        summary(doc),
				Streaming:  streamingDirections(signature),
				Deprecated: isDeprecated(doc) || strings.Contains(body, "deprecated = true"),
			})
		}
	}

	return services, methods, nil
}

func readLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}

	defer f.Close() //nolint:errcheck // read-only file, nothing to flush

	var lines []string

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}

	return lines, nil
}

// submatch returns the first group of re in line.
func submatch(re *regexp.Regexp, line string) (string, bool) {
	m := re.FindStringSubmatch(line)
	if m == nil {
		return "", false
	}

	return m[1], true
}

// rpcDeclaration returns the signature of the rpc that starts at lines[i] and the
// signature with the body of options that may follow it. Either may span several lines.
func rpcDeclaration(lines []string, i int) (signature, body string) {
	signature = lines[i]
	for j := i + 1; j < len(lines) && j <= i+4 && !protoRPCRe.MatchString(signature); j++ {
		signature += " " + strings.TrimSpace(lines[j])
	}

	body = signature
	if !strings.Contains(signature, "{") || strings.Contains(signature, "}") {
		return signature, body
	}

	for j := i + 1; j < len(lines) && j <= i+10; j++ {
		body += " " + strings.TrimSpace(lines[j])

		if strings.TrimSpace(lines[j]) == "}" {
			break
		}
	}

	return signature, body
}

// streamingDirections returns "client", "server" or "client,server" for a streaming
// rpc signature, and an empty string for a unary one.
func streamingDirections(signature string) string {
	sm := protoRPCRe.FindStringSubmatch(signature)
	if sm == nil {
		return ""
	}

	var streaming []string

	if sm[2] != "" {
		streaming = append(streaming, "client")
	}

	if sm[3] != "" {
		streaming = append(streaming, "server")
	}

	return strings.Join(streaming, ",")
}

// registeredAPIItem excludes dormant schemas whose service is not served by the OS.
func registeredAPIItem(item Item) bool {
	// The out-of-process image signer is supported but is not served by apid.
	for _, file := range append(api.AllAPIs(), signer.File_signer_signer_proto) {
		services := file.Services()
		for i := range services.Len() {
			name := string(services.Get(i).FullName())
			if item.ID == "api."+name || strings.HasPrefix(item.ID, "api."+name+".") {
				return true
			}
		}
	}
	return false
}
