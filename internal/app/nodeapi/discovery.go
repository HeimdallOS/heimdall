// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package nodeapi

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func groupVersionForDiscovery() metav1.GroupVersionForDiscovery {
	return metav1.GroupVersionForDiscovery{GroupVersion: GroupVersion, Version: Version}
}

func apiGroup() *metav1.APIGroup {
	return &metav1.APIGroup{
		APIVersion:       "v1",
		Kind:             "APIGroup",
		Name:             Group,
		Versions:         []metav1.GroupVersionForDiscovery{groupVersionForDiscovery()},
		PreferredVersion: groupVersionForDiscovery(),
	}
}

func apiGroupList() *metav1.APIGroupList {
	return &metav1.APIGroupList{
		APIVersion: "v1",
		Kind:       "APIGroupList",
		Groups:     []metav1.APIGroup{*apiGroup()},
	}
}

func apiResourceList(all []*kind) *metav1.APIResourceList {
	list := &metav1.APIResourceList{
		APIVersion:   "v1",
		Kind:         "APIResourceList",
		GroupVersion: GroupVersion,
	}

	for _, k := range all {
		list.APIResources = append(list.APIResources, k.apiResource())

		for _, sub := range k.subresources() {
			list.APIResources = append(list.APIResources, metav1.APIResource{
				Name:  k.Plural + "/" + sub,
				Kind:  k.Kind,
				Verbs: []string{verbGet},
			})
		}

		if k.TakesSnapshot {
			list.APIResources = append(list.APIResources, metav1.APIResource{
				Name:  k.Plural + "/" + subresourceSnapshot,
				Kind:  k.Kind,
				Verbs: []string{verbCreate},
			})
		}
	}

	return list
}
