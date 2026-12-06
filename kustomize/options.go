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

package kustomize

import (
	"sigs.k8s.io/kustomize/api/resmap"
)

type options struct {
	postBuildFunc func(resmap.ResMap) error
}

// Option represents a functional option for configuring the build process.
type Option func(*options)

// WithPostBuildFunc configures a function that is called with the rendered
// resources before the build returns, while the build lock is still held.
//
// Kustomize keeps the OpenAPI schema in process-wide state that every build
// resets, and ResMap and Resource methods such as ResMap.Replace read it.
// Callers that process the result through the Kustomize API should do it in
// fn, so that it does not race with concurrent builds. An error returned by
// fn is returned by the build.
func WithPostBuildFunc(fn func(resmap.ResMap) error) Option {
	return func(o *options) {
		o.postBuildFunc = fn
	}
}
