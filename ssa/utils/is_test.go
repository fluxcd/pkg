/*
Copyright 2026 The Flux authors

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package utils

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestIsClusterDefinition(t *testing.T) {
	testCases := []struct {
		name       string
		apiVersion string
		kind       string
		expected   bool
	}{
		{
			name:       "custom resource definition",
			apiVersion: "apiextensions.k8s.io/v1",
			kind:       "CustomResourceDefinition",
			expected:   true,
		},
		{
			name:       "namespace",
			apiVersion: "v1",
			kind:       "Namespace",
			expected:   true,
		},
		{
			name:       "cluster role",
			apiVersion: "rbac.authorization.k8s.io/v1",
			kind:       "ClusterRole",
			expected:   true,
		},
		{
			name:       "CSI driver",
			apiVersion: "storage.k8s.io/v1",
			kind:       "CSIDriver",
			expected:   true,
		},
		{
			name:       "CSI driver with other API group",
			apiVersion: "example.com/v1",
			kind:       "CSIDriver",
			expected:   false,
		},
		{
			name:       "config map",
			apiVersion: "v1",
			kind:       "ConfigMap",
			expected:   false,
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			object := &unstructured.Unstructured{}
			object.SetAPIVersion(tt.apiVersion)
			object.SetKind(tt.kind)

			if got := IsClusterDefinition(object); got != tt.expected {
				t.Errorf("IsClusterDefinition() = %v, want %v", got, tt.expected)
			}
		})
	}
}
