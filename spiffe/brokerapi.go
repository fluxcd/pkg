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

package spiffe

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gobuffalo/flect"
	spiffebrokerapi "github.com/spiffe/go-spiffe/v2/exp/brokerapi"
	brokerpb "github.com/spiffe/go-spiffe/v2/exp/proto/spiffe/broker"
	"github.com/spiffe/go-spiffe/v2/mtls"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/anypb"
)

// KubernetesObjectReference identifies a Kubernetes object for the SPIFFE
// Broker API. Group is the API group of the object, with an empty value
// normalized to "core" for core resources.
//
// Kind is the singular CRD kind, e.g. "OCIRepository". The Broker API resource
// plural is derived from Kind using the same library and rules as controller-gen.
// At least one of Name or UID must be set.
type KubernetesObjectReference struct {
	Group     string
	Kind      string
	Namespace string
	Name      string
	UID       string
}

// WorkloadReference returns the Broker API workload reference for the
// Kubernetes object.
func (r KubernetesObjectReference) WorkloadReference() (*brokerpb.WorkloadReference, error) {
	group := r.Group
	if group == "" {
		group = "core"
	}
	if r.Kind == "" {
		return nil, errors.New("Kubernetes object kind is required")
	}
	// This is the same transformation controller-gen applies to the default
	// CRD plural (sigs.k8s.io/controller-tools/pkg/crd/spec.go).
	plural := strings.ToLower(flect.Pluralize(r.Kind))
	if r.Name == "" && r.UID == "" {
		return nil, errors.New("Kubernetes object name or UID is required")
	}

	obj := &brokerpb.KubernetesObjectReference{
		Type: &brokerpb.KubernetesObjectType{
			Group:  group,
			Plural: plural,
		},
		Uid: r.UID,
	}
	if r.Name != "" {
		obj.Key = &brokerpb.KubernetesObjectKey{
			Namespace: r.Namespace,
			Name:      r.Name,
		}
	}

	ref, err := anypb.New(obj)
	if err != nil {
		return nil, fmt.Errorf("failed to encode Kubernetes object reference: %w", err)
	}
	return &brokerpb.WorkloadReference{Reference: ref}, nil
}

// NewBrokerAPIClient returns a client for the SPIFFE Broker API at endpoint. The endpoint must
// be a TCP gRPC target, e.g.
// dns:///spire-server.spire.svc.cluster.local:443. A target without a scheme is
// resolved with the dns resolver so that headless Kubernetes Services can be
// load-balanced across endpoints.
//
// The connection authenticates with the X.509-SVID from source and authorizes
// the Broker API endpoint with any of brokerIDs. Each ID may be an exact SPIFFE ID
// or an ID prefix, as parsed by cryptov1.ParseSPIFFEID.
func NewBrokerAPIClient(ctx context.Context, brokerIDs []string, source mtls.Source,
	options ...spiffebrokerapi.ClientOption) (*spiffebrokerapi.Client, error) {

	if len(brokerIDs) == 0 {
		return nil, errors.New("at least one SPIFFE Broker ID is required")
	}
	for i, id := range brokerIDs {
		if id == "" {
			return nil, fmt.Errorf("SPIFFE Broker ID at index %d is empty", i)
		}
	}
	if source == nil {
		return nil, errors.New("SPIFFE TLS source is required")
	}

	authorizer, err := buildTLSAuthorizer(source, brokerIDs...)
	if err != nil {
		return nil, err
	}

	// roundRobinServiceConfig makes gRPC load-balance across the endpoints
	// returned by the DNS resolver instead of pinning to a single one.
	const roundRobinServiceConfig = `{"loadBalancingConfig":[{"round_robin":{}}]}`

	options = append(options,
		spiffebrokerapi.WithMTLSSource(source),
		spiffebrokerapi.WithDialOptions(grpc.WithDefaultServiceConfig(roundRobinServiceConfig)),
	)

	return spiffebrokerapi.New(ctx, authorizer, options...)
}
