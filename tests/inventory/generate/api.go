// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	protoPackageRe = regexp.MustCompile(`^\s*package\s+([\w.]+)\s*;`)
	protoServiceRe = regexp.MustCompile(`^\s*service\s+(\w+)\s*\{`)
	protoRPCRe     = regexp.MustCompile(`^\s*rpc\s+(\w+)\s*\(\s*(stream\s+)?[\w.]+\s*\)\s*returns\s*\(\s*(stream\s+)?[\w.]+\s*\)`)
	protoRPCNameRe = regexp.MustCompile(`^\s*rpc\s+(\w+)`)
)

// collectAPI lists every gRPC service and method in api/**/*.proto, except the
// vendored definitions of third-party APIs.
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
			return err
		}

		s, m, err := parseProto(path, filepath.ToSlash(rel))
		services = append(services, s...)
		methods = append(methods, m...)

		return err
	})

	return services, methods, err
}

// parseProto extracts services and methods from one .proto file with their leading comments.
func parseProto(path, rel string) (services, methods []Item, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}

	defer f.Close() //nolint:errcheck

	var (
		lines   []string
		pkg     string
		service string
		comment []string
	)

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}

	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)

		if text, ok := strings.CutPrefix(trimmed, "//"); ok {
			comment = append(comment, strings.TrimSpace(text))

			continue
		}

		source := rel + ":" + strconv.Itoa(i+1)
		doc := strings.Join(comment, "\n")
		comment = nil

		if m := protoPackageRe.FindStringSubmatch(line); m != nil {
			pkg = m[1]

			continue
		}

		if m := protoServiceRe.FindStringSubmatch(line); m != nil {
			service = m[1]

			services = append(services, Item{
				ID:         "api." + pkg + "." + service,
				Name:       pkg + "." + service,
				Source:     source,
				Doc:        summary(doc),
				Deprecated: isDeprecated(doc),
			})

			continue
		}

		m := protoRPCNameRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}

		// A method signature may span several lines, and a method body may hold options.
		signature := line
		for j := i + 1; j < len(lines) && j <= i+4 && !protoRPCRe.MatchString(signature); j++ {
			signature += " " + strings.TrimSpace(lines[j])
		}

		body := signature
		if strings.Contains(signature, "{") && !strings.Contains(signature, "}") {
			for j := i + 1; j < len(lines) && j <= i+10; j++ {
				body += " " + strings.TrimSpace(lines[j])

				if strings.TrimSpace(lines[j]) == "}" {
					break
				}
			}
		}

		var streaming []string

		if sm := protoRPCRe.FindStringSubmatch(signature); sm != nil {
			if sm[2] != "" {
				streaming = append(streaming, "client")
			}

			if sm[3] != "" {
				streaming = append(streaming, "server")
			}
		}

		methods = append(methods, Item{
			ID:         "api." + pkg + "." + service + "." + m[1],
			Name:       service + "." + m[1],
			Source:     source,
			Doc:        summary(doc),
			Streaming:  strings.Join(streaming, ","),
			Deprecated: isDeprecated(doc) || strings.Contains(body, "deprecated = true"),
		})
	}

	return services, methods, nil
}
