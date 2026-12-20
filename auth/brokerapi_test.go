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

package auth_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/spiffe/go-spiffe/v2/bundle/jwtbundle"
	"github.com/spiffe/go-spiffe/v2/bundle/x509bundle"
	spiffebrokerapi "github.com/spiffe/go-spiffe/v2/exp/brokerapi"
	brokerpb "github.com/spiffe/go-spiffe/v2/exp/proto/spiffe/broker"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	fluxspiffe "github.com/fluxcd/pkg/spiffe"
)

const testSPIFFEID = "spiffe://example.org/ns/flux-system/ocirepository/object"

type testBrokerAPIClient struct {
	client *spiffebrokerapi.Client
	server *fakeBrokerAPIServer
}

func newTestBrokerAPIClient(t *testing.T, token string) *testBrokerAPIClient {
	t.Helper()

	sourceID := spiffeid.RequireFromString("spiffe://example.org/source-controller")
	brokerID := spiffeid.RequireFromString("spiffe://example.org/spire-agent")
	ca := newTestCA(t)

	clientSource := newStaticTLSSource(t, ca, sourceID, 1)
	serverSource := newStaticTLSSource(t, ca, brokerID, 2)
	serverTLS, err := fluxspiffe.BuildTLSConfig(serverSource, sourceID.String())
	if err != nil {
		t.Fatalf("failed to build server TLS config: %v", err)
	}

	td := sourceID.TrustDomain()
	bundle := jwtbundle.New(td)
	if err := bundle.AddJWTAuthority("test", &ca.key.PublicKey); err != nil {
		t.Fatalf("failed to add JWT authority: %v", err)
	}
	bundleBytes, err := bundle.Marshal()
	if err != nil {
		t.Fatalf("failed to marshal JWT bundle: %v", err)
	}

	handler := &fakeBrokerAPIServer{
		token:    token,
		spiffeID: testSPIFFEID,
		jwtBundles: &brokerpb.SubscribeToJWTBundlesResponse{
			Bundles: map[string][]byte{td.IDString(): bundleBytes},
		},
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	brokerpb.RegisterAPIServer(server, handler)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	client, err := fluxspiffe.NewBrokerAPIClient(ctx, []string{brokerID.String()}, clientSource,
		spiffebrokerapi.WithAddr("tcp://"+listener.Addr().String()),
	)
	if err != nil {
		t.Fatalf("failed to create Broker API client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	return &testBrokerAPIClient{client: client, server: handler}
}

func (c *testBrokerAPIClient) Calls() int {
	return c.server.Calls()
}

func (c *testBrokerAPIClient) References() []*brokerpb.KubernetesObjectReference {
	return c.server.References()
}

func (c *testBrokerAPIClient) Requests() [][]string {
	return c.server.Requests()
}

type fakeBrokerAPIServer struct {
	brokerpb.UnimplementedAPIServer

	token      string
	spiffeID   string
	jwtBundles *brokerpb.SubscribeToJWTBundlesResponse

	mtx      sync.Mutex
	calls    int
	refs     []*brokerpb.KubernetesObjectReference
	requests [][]string
}

func (s *fakeBrokerAPIServer) FetchJWTSVID(_ context.Context,
	req *brokerpb.FetchJWTSVIDRequest) (*brokerpb.FetchJWTSVIDResponse, error) {

	if req.GetReference() == nil || req.GetReference().GetReference() == nil {
		return nil, status.Error(codes.InvalidArgument, "workload reference is required")
	}
	var obj brokerpb.KubernetesObjectReference
	if err := req.GetReference().GetReference().UnmarshalTo(&obj); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "failed to decode workload reference: %v", err)
	}

	s.mtx.Lock()
	s.calls++
	s.refs = append(s.refs, &obj)
	s.requests = append(s.requests, append([]string(nil), req.GetAudience()...))
	s.mtx.Unlock()

	return &brokerpb.FetchJWTSVIDResponse{
		Svids: []*brokerpb.JWTSVID{{
			SpiffeId: s.spiffeID,
			Svid:     s.token,
		}},
	}, nil
}

func (s *fakeBrokerAPIServer) SubscribeToJWTBundles(
	_ *brokerpb.SubscribeToJWTBundlesRequest,
	stream grpc.ServerStreamingServer[brokerpb.SubscribeToJWTBundlesResponse]) error {

	if err := stream.Send(s.jwtBundles); err != nil {
		return err
	}
	<-stream.Context().Done()
	return nil
}

func (s *fakeBrokerAPIServer) Calls() int {
	s.mtx.Lock()
	defer s.mtx.Unlock()
	return s.calls
}

func (s *fakeBrokerAPIServer) References() []*brokerpb.KubernetesObjectReference {
	s.mtx.Lock()
	defer s.mtx.Unlock()
	return append([]*brokerpb.KubernetesObjectReference(nil), s.refs...)
}

func (s *fakeBrokerAPIServer) Requests() [][]string {
	s.mtx.Lock()
	defer s.mtx.Unlock()
	requests := make([][]string, 0, len(s.requests))
	for _, request := range s.requests {
		requests = append(requests, append([]string(nil), request...))
	}
	return requests
}

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("failed to create CA certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("failed to parse CA certificate: %v", err)
	}
	return &testCA{cert: cert, key: key}
}

func (ca *testCA) newCertificate(t *testing.T, id spiffeid.ID, serial int64) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate SVID key: %v", err)
	}
	uri, err := url.Parse(id.String())
	if err != nil {
		t.Fatalf("failed to parse SPIFFE ID: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		URIs:         []*url.URL{uri},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("failed to create SVID certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("failed to parse SVID certificate: %v", err)
	}
	return cert, key
}

type staticTLSSource struct {
	svid    *x509svid.SVID
	bundles *x509bundle.Set
}

func newStaticTLSSource(t *testing.T, ca *testCA, id spiffeid.ID, serial int64) *staticTLSSource {
	t.Helper()

	cert, key := ca.newCertificate(t, id, serial)
	bundle := x509bundle.FromX509Authorities(id.TrustDomain(), []*x509.Certificate{ca.cert})
	return &staticTLSSource{
		svid: &x509svid.SVID{
			ID:           id,
			Certificates: []*x509.Certificate{cert},
			PrivateKey:   key,
		},
		bundles: x509bundle.NewSet(bundle),
	}
}

func (s *staticTLSSource) GetX509SVID() (*x509svid.SVID, error) {
	return s.svid, nil
}

func (s *staticTLSSource) GetX509BundleForTrustDomain(trustDomain spiffeid.TrustDomain) (*x509bundle.Bundle, error) {
	return s.bundles.GetX509BundleForTrustDomain(trustDomain)
}
