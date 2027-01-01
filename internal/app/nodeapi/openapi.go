// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	openapiv2 "github.com/google/gnostic-models/openapiv2"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const (
	pathOpenAPIV2 = "/openapi/v2"
	pathOpenAPIV3 = "/openapi/v3"

	// kubectl reads the document of version 2 only as protobuf. The type it asks for isn't a valid
	// media type, and therefore the answer has another one, as in kube-apiserver.
	acceptOpenAPIV2      = "application/com.github.proto-openapi.spec.v2@v1.0+protobuf"
	contentTypeOpenAPIV2 = "application/com.github.proto-openapi.spec.v2.v1.0+protobuf"

	openAPITitle = "HeimdallOS node API"
	schemaPrefix = "dev.heimdallos.node." + Version + "."
)

// serveOpenAPI answers the paths of the OpenAPI documents, and reports whether path was one of them.
//
// kubectl reads them before it creates an object, to find out whether the server checks the fields,
// and gives up when they are missing. nodeapi always checks the fields itself, see decodeAction.
//
// kube-apiserver adds the documents that the index lists to its own. Up to version 1.37, kubectl then
// looks for a PATCH of our kinds, finds none, and lists the CRDs to go on, which only an administrator
// may do. It goes on without that when it doesn't find the group at all. So for the cluster API, the
// index is empty.
func (s *Server) serveOpenAPI(w http.ResponseWriter, r *http.Request, c *caller, path string) bool {
	switch path {
	case pathOpenAPIV2:
		s.serveOpenAPIV2(w, r)
	case pathOpenAPIV3, pathOpenAPIV3 + "/apis/" + GroupVersion:
		if path == pathOpenAPIV3 && c.Aggregated {
			s.writeJSON(w, http.StatusOK, object{"paths": object{}})

			return true
		}

		all, err := kinds(r.Context(), s.local.machine.Resources())
		if err != nil {
			s.writeError(w, err)

			return true
		}

		doc := openAPIV3(all)

		if path == pathOpenAPIV3 {
			s.serveOpenAPIIndex(w, doc)
		} else {
			s.writeJSON(w, http.StatusOK, doc)
		}
	default:
		return false
	}

	return true
}

// serveOpenAPIIndex lists the document of the group. Its hash tells clients when to read it again.
func (s *Server) serveOpenAPIIndex(w http.ResponseWriter, doc object) {
	raw, err := json.Marshal(doc)
	if err != nil {
		s.writeError(w, fmt.Errorf("encoding the OpenAPI document: %w", err))

		return
	}

	hash := sha256.Sum256(raw)
	groupPath := "apis/" + GroupVersion

	s.writeJSON(w, http.StatusOK, object{
		"paths": object{
			groupPath: object{"serverRelativeURL": pathOpenAPIV3 + "/" + groupPath + "?hash=" + hex.EncodeToString(hash[:])},
		},
	})
}

// serveOpenAPIV2 answers with a document which describes nothing. Up to version 1.37, kubectl checks
// an object with it when the kind has no PATCH, and lets kinds pass that it does not find there.
func (s *Server) serveOpenAPIV2(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Accept"), acceptOpenAPIV2) {
		s.writeJSON(w, http.StatusOK, object{"swagger": "2.0", "info": openAPIInfo(), "paths": object{}})

		return
	}

	raw, err := proto.Marshal(&openapiv2.Document{
		Swagger: "2.0",
		Info:    &openapiv2.Info{Title: openAPITitle, Version: Version},
		Paths:   &openapiv2.Paths{},
	})
	if err != nil {
		s.writeError(w, fmt.Errorf("encoding the OpenAPI document: %w", err))

		return
	}

	w.Header().Set("Content-Type", contentTypeOpenAPIV2)

	if _, err = w.Write(raw); err != nil {
		s.logger.Debug("failed to write a response", zap.Error(err))
	}
}

func openAPIInfo() object {
	return object{"title": openAPITitle, "version": Version}
}

// openAPIV3 describes the requests for every kind, without the subresources. The fields of the
// objects are left open.
func openAPIV3(all []*kind) object {
	paths, schemas := object{}, object{}

	for _, k := range all {
		path := "/apis/" + GroupVersion + "/" + k.Plural
		schemas[schemaPrefix+k.Kind] = object{
			"type":                                 "object",
			"x-kubernetes-group-version-kind":      []object{openAPIKind(k)},
			"x-kubernetes-preserve-unknown-fields": true,
		}

		collection := object{}

		if k.allows(verbList) {
			collection["get"] = openAPIOperation(k, verbList, stringParameter("query", "labelSelector", "Restricts the list to the objects with these labels."))
		}

		if k.allows(verbCreate) {
			create := openAPIOperation(k, "post",
				stringParameter("query", "dryRun", "With the value All, the answer says what would happen, and nothing is done."),
				stringParameter("query", "fieldValidation", "Objects with unknown fields are always refused, whatever the value is."),
			)
			create["requestBody"] = object{"required": true, "content": openAPIContent(openAPISchemaRef(k))}
			collection["post"] = create
		}

		if len(collection) > 0 {
			paths[path] = collection
		}

		if k.allows(verbGet) {
			name := stringParameter("path", "name", "The name of the object.")
			name["required"] = true

			paths[path+"/{name}"] = object{"get": openAPIOperation(k, verbGet, name)}
		}
	}

	return object{
		"openapi":    "3.0.0",
		"info":       openAPIInfo(),
		"paths":      paths,
		"components": object{"schemas": schemas},
	}
}

// openAPIOperation describes one operation; action is what Kubernetes calls it in its documents.
func openAPIOperation(k *kind, action string, parameters ...object) object {
	code, content := "200", openAPIContent(openAPISchemaRef(k))

	switch action {
	case "post":
		code = "201"
	case verbList:
		content = openAPIContent(object{
			"type":       "object",
			"properties": object{"items": object{"type": "array", "items": openAPISchemaRef(k)}},
		})
	}

	return object{
		"operationId": action + k.Kind,
		"parameters":  parameters,
		"responses": object{
			code: object{"description": "OK", "content": content},
		},
		"x-kubernetes-action":             action,
		"x-kubernetes-group-version-kind": openAPIKind(k),
	}
}

func openAPIContent(schema object) object {
	return object{"application/json": object{"schema": schema}}
}

func openAPISchemaRef(k *kind) object {
	return object{"$ref": "#/components/schemas/" + schemaPrefix + k.Kind}
}

func openAPIKind(k *kind) object {
	return object{"group": Group, "version": Version, "kind": k.Kind}
}

// stringParameter describes a parameter in the path or in the query of a request.
func stringParameter(in, name, description string) object {
	return object{"name": name, "in": in, "description": description, "schema": object{"type": "string"}}
}
