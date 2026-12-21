/*
Copyright 2025 The Flux authors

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

package auth

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/spiffe/go-spiffe/v2/exp/brokerapi"
	"sigs.k8s.io/controller-runtime/pkg/client"

	cryptov1 "github.com/fluxcd/pkg/apis/crypto/v1"
	"github.com/fluxcd/pkg/auth/kubernetes"
	"github.com/fluxcd/pkg/cache"
)

// Option is a functional option for the auth package.
type Option func(*Options)

// Options contains options for configuring the behavior of the provider methods.
// Not all providers/methods support all options.
type Options struct {
	Client          client.Client
	Cache           *cache.TokenCache
	SPIFFEBrokerAPI *brokerapi.Client

	// Object entitled to the identity.
	ObjectReference ObjectReference

	// Object involved in the operation, i.e. the object using the identity.
	// It is used for cache entries.
	InvolvedObjectReference ObjectReference
	CacheOperation          string

	// ServiceAccount for the Kubernetes credential provider.
	ServiceAccountName string

	// Whether to exchange a workload credential for a provider access
	// credential instead of using the controller's own identity. The workload
	// may be an object or the environment.
	performCredentialExchange bool

	// Identity for credentials that are not backed by a ServiceAccount. When
	// set, these take precedence over the ServiceAccount-derived identity.
	genericProviderIdentity string
	awsRoleSessionName      string

	// Credential acquisition.
	CredentialProvider   string
	CredentialType       string
	CredentialExpiration time.Duration
	CredentialUsername   string
	CredentialAudiences  []string

	// JWTCredential is a pre-acquired JWT credential to exchange for a provider
	// access credential. When set, it is used instead of acquiring a credential
	// with the configured credential provider.
	JWTCredential *JWTCredential

	// Request configuration.
	Scopes        []string
	ProxyURL      *url.URL
	GitURL        *url.URL
	AllowShellOut bool

	// Remote Kubernetes cluster connection.
	ClusterResource string
	ClusterAddress  string
	CAData          string

	// AWS.
	AWSRoleARN     string
	AWSRegion      string
	AWSSTSEndpoint string
	AWSClusterName string

	// Azure.
	AzureTenantID       string
	AzureClientID       string
	AzureSubscriptionID string
	AzureResourceGroup  string
	AzureClusterName    string

	// GCP.
	GCPWorkloadIdentityProvider string
	GCPServiceAccount           string

	// Docker Hub.
	DockerHubOIDCConnectionID string
}

// ObjectReference identifies the Flux object entitled to the identity. It is
// used for resolving the ServiceAccount namespace and, later, for SPIFFE.
type ObjectReference struct {
	APIGroup  string
	Kind      string
	Name      string
	Namespace string
	UID       string
}

// involvedObject returns the cache involved object for the options.
func (o *Options) involvedObject() cache.InvolvedObject {
	return cache.InvolvedObject{
		Kind:      o.InvolvedObjectReference.Kind,
		Name:      o.InvolvedObjectReference.Name,
		Namespace: o.InvolvedObjectReference.Namespace,
		Operation: o.CacheOperation,
	}
}

// OptionsFromSpec returns the options derived from a validated
// authentication configuration produced by
// github.com/fluxcd/pkg/apis/crypto.
func OptionsFromSpec(authSpec *cryptov1.AuthSpec) []Option {
	if authSpec == nil {
		return nil
	}
	var opts []Option
	if c := authSpec.Credential; c != nil {
		if authSpec.OptedIn() {
			opts = append(opts, WithCredentialProvider(c.Provider))
			opts = append(opts, WithCredentialType(c.Type))
		}
		if c.Expiration != 0 {
			opts = append(opts, WithCredentialExpiration(c.Expiration))
		}
		if c.Username != "" {
			opts = append(opts, WithCredentialUsername(c.Username))
		}
		if len(c.Audiences) > 0 {
			opts = append(opts, WithCredentialAudiences(c.Audiences...))
		}
	}
	if a := authSpec.AWS; a != nil {
		if a.RoleARN != "" {
			opts = append(opts, WithAWSRoleARN(a.RoleARN))
		}
		if a.STSEndpoint != "" {
			opts = append(opts, WithAWSSTSEndpoint(a.STSEndpoint))
		}
		if a.Cluster != nil {
			if a.Cluster.Region != "" {
				opts = append(opts, WithAWSRegion(a.Cluster.Region))
			}
			if a.Cluster.Name != "" {
				opts = append(opts, WithAWSClusterName(a.Cluster.Name))
			}
		}
	}
	if a := authSpec.Azure; a != nil {
		if a.TenantID != "" {
			opts = append(opts, WithAzureTenantID(a.TenantID))
		}
		if a.ClientID != "" {
			opts = append(opts, WithAzureClientID(a.ClientID))
		}
		if a.Cluster != nil {
			if a.Cluster.SubscriptionID != "" {
				opts = append(opts, WithAzureSubscriptionID(a.Cluster.SubscriptionID))
			}
			if a.Cluster.ResourceGroup != "" {
				opts = append(opts, WithAzureResourceGroup(a.Cluster.ResourceGroup))
			}
			if a.Cluster.Name != "" {
				opts = append(opts, WithAzureClusterName(a.Cluster.Name))
			}
		}
	}
	if g := authSpec.GCP; g != nil {
		if g.WorkloadIdentityProvider != "" {
			opts = append(opts, WithGCPWorkloadIdentityProvider(g.WorkloadIdentityProvider))
		}
		if g.ServiceAccount != "" {
			opts = append(opts, WithGCPServiceAccount(g.ServiceAccount))
		}
	}
	if d := authSpec.DockerHub; d != nil && d.OIDCConnectionID != "" {
		opts = append(opts, WithDockerHubOIDCConnectionID(d.OIDCConnectionID))
	}
	return opts
}

// WithClient sets the controller-runtime client for the provider.
func WithClient(client client.Client) Option {
	return func(o *Options) {
		o.Client = client
	}
}

// WithCache sets the token cache.
func WithCache(cache cache.TokenCache) Option {
	return func(o *Options) {
		o.Cache = &cache
	}
}

// WithSPIFFEBrokerAPI sets the client used to fetch JWT-SVIDs for the `spiffe`
// credential provider. When unset, JWT-SVIDs are fetched from the SPIFFE
// Workload API instead.
func WithSPIFFEBrokerAPI(client *brokerapi.Client) Option {
	return func(o *Options) {
		o.SPIFFEBrokerAPI = client
	}
}

// WithObject sets the reference to the Flux object entitled to the identity.
// The group and kind are provided explicitly because the object may not carry
// its TypeMeta, e.g. when it was retrieved from the API server with its
// concrete type. It also sets the involved object reference, unless overridden
// by a later call to WithInvolvedObject.
func WithObject(group, kind string, obj client.Object) Option {
	return func(o *Options) {
		ref := newObjectReference(group, kind, obj)
		o.ObjectReference = ref
		o.InvolvedObjectReference = ref
	}
}

// WithInvolvedObject sets the reference to the Flux object involved in the
// operation for cache entry purposes. It is used when the object entitled to
// the identity is not the one using it, e.g. an ImagePolicy using an
// ImageRepository's identity. The group and kind are provided explicitly
// because the object may not carry its TypeMeta.
func WithInvolvedObject(group, kind string, obj client.Object) Option {
	return func(o *Options) {
		o.InvolvedObjectReference = newObjectReference(group, kind, obj)
	}
}

// WithCacheOperation sets the operation performed on the Flux object, for cache
// entry purposes.
func WithCacheOperation(operation string) Option {
	return func(o *Options) {
		o.CacheOperation = operation
	}
}

// WithServiceAccountName sets the ServiceAccount name for the token and
// enables credential exchange.
func WithServiceAccountName(name string) Option {
	return func(o *Options) {
		o.ServiceAccountName = name
		o.performCredentialExchange = true
	}
}

// WithIdentity sets the identity for credential providers that are not backed
// by a ServiceAccount, e.g. the `github` and `forgejo` credential providers,
// and enables credential exchange.
//
// The identity is used to identify the workload in provider-specific contexts,
// such as provider identities and other provider-specific identifiers.
func WithIdentity(identity string) Option {
	return func(o *Options) {
		o.genericProviderIdentity = identity
		o.awsRoleSessionName = identity
		o.performCredentialExchange = true
	}
}

// WithJWTCredential sets a pre-acquired JWT credential to exchange for a
// provider access credential and enables credential exchange. It is intended
// for consumers that already hold a JWT credential, e.g. an OIDC token read
// from a file or signed with a private key, and therefore do not need a
// credential provider.
//
// It takes precedence over the configured credential provider.
func WithJWTCredential(credential JWTCredential) Option {
	return func(o *Options) {
		o.JWTCredential = &credential
		o.performCredentialExchange = true
	}
}

// WithCredentialProvider sets the credential provider, one of `kubernetes`,
// `spiffe`, `github` or `forgejo`.
func WithCredentialProvider(provider string) Option {
	return func(o *Options) {
		o.CredentialProvider = provider
	}
}

// WithCredentialType sets the credential type, one of `jwt` or `x509`.
func WithCredentialType(credentialType string) Option {
	return func(o *Options) {
		o.CredentialType = credentialType
	}
}

// WithCredentialExpiration sets the requested credential expiration.
func WithCredentialExpiration(expiration time.Duration) Option {
	return func(o *Options) {
		o.CredentialExpiration = expiration
	}
}

// WithCredentialUsername sets the optional username to authenticate with the
// service.
func WithCredentialUsername(username string) Option {
	return func(o *Options) {
		o.CredentialUsername = username
	}
}

// WithCredentialAudiences sets the audiences for the Kubernetes ServiceAccount token.
func WithCredentialAudiences(audiences ...string) Option {
	return func(o *Options) {
		o.CredentialAudiences = audiences
	}
}

// WithScopes sets the scopes for the token.
func WithScopes(scopes ...string) Option {
	return func(o *Options) {
		o.Scopes = scopes
	}
}

// WithProxyURL sets a *url.URL for an HTTP/S proxy for acquiring the token.
func WithProxyURL(proxyURL url.URL) Option {
	return func(o *Options) {
		o.ProxyURL = &proxyURL
	}
}

// WithGitURL sets the Git repository URL used by Git credential providers.
func WithGitURL(gitURL url.URL) Option {
	return func(o *Options) {
		o.GitURL = &gitURL
	}
}

// WithAllowShellOut allows the provider to shell out to binary tools
// for acquiring controller tokens. MUST be used only by the Flux CLI,
// i.e. in the github.com/fluxcd/flux2 Git repository.
func WithAllowShellOut() Option {
	return func(o *Options) {
		o.AllowShellOut = true
	}
}

// WithClusterResource sets the cluster resource for creating a REST config.
// Must be the fully qualified name of the cluster resource in the cloud
// provider API.
func WithClusterResource(clusterResource string) Option {
	return func(o *Options) {
		o.ClusterResource = clusterResource
	}
}

// WithClusterAddress sets the cluster address for creating a REST config.
// This address is used to select the correct cluster endpoint and CA data
// when the provider has a list of endpoints to choose from, or to simply
// validate the address against the cluster resource when the provider
// returns a single endpoint. This is optional, providers returning a list
// of endpoints will select the first one if no address is provided.
func WithClusterAddress(clusterAddress string) Option {
	return func(o *Options) {
		o.ClusterAddress = clusterAddress
	}
}

// WithCAData sets the CA data for credentials that require a CA,
// e.g. for Kubernetes REST config.
func WithCAData(caData string) Option {
	return func(o *Options) {
		o.CAData = caData
	}
}

// WithAWSRoleARN sets the AWS IAM Role ARN.
func WithAWSRoleARN(roleARN string) Option {
	return func(o *Options) {
		o.AWSRoleARN = roleARN
	}
}

// WithAWSRegion sets the region for the AWS STS service.
func WithAWSRegion(stsRegion string) Option {
	return func(o *Options) {
		o.AWSRegion = stsRegion
	}
}

// WithAWSSTSEndpoint sets the endpoint for the AWS STS service.
func WithAWSSTSEndpoint(stsEndpoint string) Option {
	return func(o *Options) {
		o.AWSSTSEndpoint = stsEndpoint
	}
}

// WithAWSClusterName sets the AWS EKS cluster name.
func WithAWSClusterName(clusterName string) Option {
	return func(o *Options) {
		o.AWSClusterName = clusterName
	}
}

// WithAzureTenantID sets the Microsoft Entra tenant ID.
func WithAzureTenantID(tenantID string) Option {
	return func(o *Options) {
		o.AzureTenantID = tenantID
	}
}

// WithAzureClientID sets the Microsoft Entra client ID.
func WithAzureClientID(clientID string) Option {
	return func(o *Options) {
		o.AzureClientID = clientID
	}
}

// WithAzureSubscriptionID sets the Azure subscription ID.
func WithAzureSubscriptionID(subscriptionID string) Option {
	return func(o *Options) {
		o.AzureSubscriptionID = subscriptionID
	}
}

// WithAzureResourceGroup sets the Azure resource group.
func WithAzureResourceGroup(resourceGroup string) Option {
	return func(o *Options) {
		o.AzureResourceGroup = resourceGroup
	}
}

// WithAzureClusterName sets the Azure AKS cluster name.
func WithAzureClusterName(clusterName string) Option {
	return func(o *Options) {
		o.AzureClusterName = clusterName
	}
}

// WithGCPWorkloadIdentityProvider sets the GCP Workload Identity Provider.
func WithGCPWorkloadIdentityProvider(wip string) Option {
	return func(o *Options) {
		o.GCPWorkloadIdentityProvider = wip
	}
}

// WithGCPServiceAccount sets the GCP Service Account email.
func WithGCPServiceAccount(serviceAccount string) Option {
	return func(o *Options) {
		o.GCPServiceAccount = serviceAccount
	}
}

// WithDockerHubOIDCConnectionID sets the Docker Hub OIDC connection ID.
func WithDockerHubOIDCConnectionID(connectionID string) Option {
	return func(o *Options) {
		o.DockerHubOIDCConnectionID = connectionID
	}
}

// Apply applies the given slice of Option(s) to the Options struct.
func (o *Options) Apply(opts ...Option) {
	for _, opt := range opts {
		opt(o)
	}
}

// ServiceAccountRef returns the ServiceAccount object for the token. If the
// object was not set explicitly, it is built from the configured name and
// namespace.
func (o *Options) ServiceAccountRef() *kubernetes.ServiceAccountReference {
	if o.ServiceAccountName == "" {
		return nil
	}
	return &kubernetes.ServiceAccountReference{
		Name:      o.ServiceAccountName,
		Namespace: o.ObjectReference.Namespace,
	}
}

// GenericProviderIdentity returns the identity used by the generic service
// provider. When not set explicitly, it falls back to the ServiceAccount
// identity.
func (o *Options) GenericProviderIdentity() string {
	if o.genericProviderIdentity != "" {
		return o.genericProviderIdentity
	}
	if sa := o.ServiceAccountRef(); sa != nil {
		return fmt.Sprintf("system:serviceaccount:%s:%s", sa.Namespace, sa.Name)
	}
	return ""
}

// AWSRoleSessionSubdomain returns the AWS role session name subdomain. When
// not set explicitly, it falls back to the ServiceAccount identity, including
// the AWS region to identify the EKS cluster.
func (o *Options) AWSRoleSessionSubdomain() string {
	if o.awsRoleSessionName != "" {
		return o.awsRoleSessionName
	}
	if sa := o.ServiceAccountRef(); sa != nil {
		return fmt.Sprintf("%s.%s.%s", sa.Name, sa.Namespace, o.AWSRegion)
	}
	return ""
}

// GetHTTPClient returns a *http.Client with appropriate timeouts and proxy settings.
// The client includes a 10-second timeout to prevent indefinite hangs during token acquisition.
func (o *Options) GetHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()

	if o.ProxyURL != nil {
		transport.Proxy = http.ProxyURL(o.ProxyURL)
	}

	return &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
	}
}

// credentialProvider returns the configured credential provider, defaulting to
// Kubernetes for backward compatibility with RFC-0010.
func (o *Options) credentialProvider() string {
	if o.CredentialProvider == "" {
		return cryptov1.CredentialProviderKubernetes
	}
	return o.CredentialProvider
}

// credentialType returns the configured credential type, defaulting to JWT for
// backward compatibility with RFC-0010.
func (o *Options) credentialType() string {
	if o.CredentialType == "" {
		return cryptov1.CredentialTypeJWT
	}
	return o.CredentialType
}

func newObjectReference(group, kind string, obj client.Object) ObjectReference {
	return ObjectReference{
		APIGroup:  group,
		Kind:      kind,
		Name:      obj.GetName(),
		Namespace: obj.GetNamespace(),
		UID:       string(obj.GetUID()),
	}
}
