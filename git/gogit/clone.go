/*
Copyright 2022 The Flux authors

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

package gogit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	extgogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/fluxcd/pkg/git"
	"github.com/fluxcd/pkg/git/internal/build"
	"github.com/fluxcd/pkg/git/repository"
	"github.com/fluxcd/pkg/version"
)

const tagDereferenceSuffix = "^{}"

func (g *Client) cloneBranch(ctx context.Context, url, branch string, opts repository.CloneConfig) (*git.Commit, error) {
	if g.authOpts == nil {
		return nil, fmt.Errorf("unable to checkout repo with an empty set of auth options")
	}
	authMethod, err := transportAuth(g.authOpts, g.useDefaultKnownHosts)
	if err != nil {
		return nil, fmt.Errorf("unable to construct auth method with options: %w", err)
	}

	ref := plumbing.NewBranchReferenceName(branch)
	// check if previous revision has changed before attempting to clone
	if lastObserved := git.TransformRevision(opts.LastObservedCommit); lastObserved != "" {
		head, err := g.getRemoteHEAD(ctx, url, ref, authMethod)
		if err != nil {
			return nil, err
		}
		hash := git.ExtractHashFromRevision(head)
		shortRef := fmt.Sprintf("%s@%s", branch, hash.Digest())
		if head != "" && shortRef == lastObserved {
			// Construct a non-concrete commit with the existing information.
			c := &git.Commit{
				Hash:      hash,
				Reference: plumbing.NewBranchReferenceName(branch).String(),
			}
			return c, nil
		}
	}

	var depth int
	if opts.ShallowClone {
		depth = 1
	}
	cloneOpts := &extgogit.CloneOptions{
		URL:               url,
		Auth:              authMethod,
		RemoteName:        git.DefaultRemote,
		ReferenceName:     plumbing.NewBranchReferenceName(branch),
		SingleBranch:      g.singleBranch,
		NoCheckout:        len(opts.SparseCheckoutDirectories) != 0,
		Depth:             depth,
		RecurseSubmodules: recurseSubmodules(opts.RecurseSubmodules),
		Progress:          nil,
		Tags:              extgogit.NoTags,
		ClientCert:        clientCert(g.authOpts),
		ClientKey:         clientKey(g.authOpts),
		CABundle:          caBundle(g.authOpts),
		ProxyOptions:      g.proxy,
	}

	repo, err := extgogit.CloneContext(ctx, g.storer, g.worktreeFS, cloneOpts)
	if err != nil {
		if err == transport.ErrRepositoryNotFound || isRemoteBranchNotFoundErr(err, ref.String()) {
			return nil, git.ErrRepositoryNotFound{
				Message: fmt.Sprintf("unable to clone: %s", err),
				URL:     url,
			}
		}
		// Directly cloning an empty Git repo to a directory fails with this error.
		// We check for the error and then init a new Git repo in that directory
		// (which represents an empty repository).
		if err == transport.ErrEmptyRemoteRepository {
			if err = os.RemoveAll(g.path); err == nil {
				if err = g.Init(ctx, url, branch); err == nil {
					return nil, nil
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("unable to clone '%s': %w", url, err)
		}
	}

	if len(opts.SparseCheckoutDirectories) != 0 {
		w, err := repo.Worktree()
		if err != nil {
			return nil, fmt.Errorf("unable to open repo worktree: %w", err)
		}
		err = w.Checkout(&extgogit.CheckoutOptions{
			Branch:                    ref,
			SparseCheckoutDirectories: opts.SparseCheckoutDirectories,
		})
		if err != nil {
			return nil, fmt.Errorf("unable to sparse checkout branch '%s': %w", branch, err)
		}
	}

	head, err := repo.Head()
	if err != nil {
		return nil, fmt.Errorf("unable to resolve HEAD of branch '%s': %w", branch, err)
	}
	cc, err := repo.CommitObject(head.Hash())
	if err != nil {
		return nil, fmt.Errorf("unable to resolve commit object for HEAD '%s': %w", head.Hash(), err)
	}
	g.repository = repo
	g.sparseCheckoutDirectories = opts.SparseCheckoutDirectories
	return build.CommitWithRef(cc, nil, ref)
}

func (g *Client) cloneTag(ctx context.Context, url, tag string, opts repository.CloneConfig) (*git.Commit, error) {
	if g.authOpts == nil {
		return nil, fmt.Errorf("unable to checkout repo with an empty set of auth options")
	}

	authMethod, err := transportAuth(g.authOpts, g.useDefaultKnownHosts)
	if err != nil {
		return nil, fmt.Errorf("unable to construct auth method with options: %w", err)
	}

	ref := plumbing.NewTagReferenceName(tag)
	// check if previous revision has changed before attempting to clone
	if lastObserved := git.TransformRevision(opts.LastObservedCommit); lastObserved != "" {
		head, err := g.getRemoteHEAD(ctx, url, ref, authMethod)
		if err != nil {
			return nil, err
		}
		hash := git.ExtractHashFromRevision(head)
		shortRef := fmt.Sprintf("%s@%s", tag, hash.Digest())
		if head != "" && shortRef == lastObserved {
			// Construct a non-concrete commit with the existing information.
			c := &git.Commit{
				Hash:      hash,
				Reference: ref.String(),
			}
			return c, nil
		}
	}

	var depth int
	if opts.ShallowClone {
		depth = 1
	}
	cloneOpts := &extgogit.CloneOptions{
		URL:               url,
		Auth:              authMethod,
		RemoteName:        git.DefaultRemote,
		ReferenceName:     plumbing.NewTagReferenceName(tag),
		SingleBranch:      g.singleBranch,
		NoCheckout:        len(opts.SparseCheckoutDirectories) != 0,
		Depth:             depth,
		RecurseSubmodules: recurseSubmodules(opts.RecurseSubmodules),
		Progress:          nil,
		// Ask for the tag object that points to the commit to be sent as well.
		Tags:         extgogit.TagFollowing,
		ClientCert:   clientCert(g.authOpts),
		ClientKey:    clientKey(g.authOpts),
		CABundle:     caBundle(g.authOpts),
		ProxyOptions: g.proxy,
	}

	repo, err := extgogit.CloneContext(ctx, g.storer, g.worktreeFS, cloneOpts)
	if err != nil {
		if err == transport.ErrEmptyRemoteRepository || err == transport.ErrRepositoryNotFound || isRemoteBranchNotFoundErr(err, ref.String()) {
			return nil, git.ErrRepositoryNotFound{
				Message: fmt.Sprintf("unable to clone: %s", err),
				URL:     url,
			}
		}
		return nil, fmt.Errorf("unable to clone '%s': %w", url, err)
	}

	if len(opts.SparseCheckoutDirectories) != 0 {
		w, err := repo.Worktree()
		if err != nil {
			return nil, fmt.Errorf("unable to open repo worktree: %w", err)
		}
		err = w.Checkout(&extgogit.CheckoutOptions{
			Branch:                    ref,
			SparseCheckoutDirectories: opts.SparseCheckoutDirectories,
		})
		if err != nil {
			return nil, fmt.Errorf("unable to sparse checkout tag '%s': %w", tag, err)
		}
	}

	head, err := repo.Head()
	if err != nil {
		return nil, fmt.Errorf("unable to resolve HEAD of tag '%s': %w", tag, err)
	}
	cc, err := repo.CommitObject(head.Hash())
	if err != nil {
		return nil, fmt.Errorf("unable to resolve commit object for HEAD '%s': %w", head.Hash(), err)
	}

	tagRef, err := repo.Tag(tag)
	if err != nil {
		return nil, fmt.Errorf("unable to find reference for tag '%s': %w", tag, err)
	}

	tagObj, err := repo.TagObject(tagRef.Hash())
	if err != nil && err != plumbing.ErrObjectNotFound {
		return nil, fmt.Errorf("unable to resolve tag object for tag '%s' with hash '%s': %w", tag, tagRef.Hash(), err)
	}

	g.repository = repo
	g.sparseCheckoutDirectories = opts.SparseCheckoutDirectories
	return build.CommitWithRef(cc, tagObj, ref)
}

func (g *Client) cloneCommit(ctx context.Context, url, commit string, opts repository.CloneConfig) (*git.Commit, error) {
	authMethod, err := transportAuth(g.authOpts, g.useDefaultKnownHosts)
	if err != nil {
		return nil, fmt.Errorf("unable to construct auth method with options: %w", err)
	}

	// we only want to fetch tags if the refname provided is a tag
	// and does not have the dereference suffix.
	tagStrategy := extgogit.NoTags
	if plumbing.ReferenceName(opts.RefName).IsTag() && !strings.HasSuffix(opts.RefName, tagDereferenceSuffix) {
		tagStrategy = extgogit.TagFollowing
	}
	cloneOpts := &extgogit.CloneOptions{
		URL:               url,
		Auth:              authMethod,
		RemoteName:        git.DefaultRemote,
		SingleBranch:      false,
		NoCheckout:        len(opts.SparseCheckoutDirectories) != 0,
		RecurseSubmodules: recurseSubmodules(opts.RecurseSubmodules),
		Progress:          nil,
		Tags:              tagStrategy,
		ClientCert:        clientCert(g.authOpts),
		ClientKey:         clientKey(g.authOpts),
		CABundle:          caBundle(g.authOpts),
		ProxyOptions:      g.proxy,
	}
	if opts.Branch != "" {
		cloneOpts.SingleBranch = g.singleBranch
		cloneOpts.ReferenceName = plumbing.NewBranchReferenceName(opts.Branch)
	} else {
		cloneOpts.ReferenceName = plumbing.HEAD
	}

	var repo *extgogit.Repository
	// Keep the existing clone when a branch constrains the commit, when a
	// ref may require tags, or when submodule initialization is requested.
	if opts.ShallowClone && opts.Branch == "" && opts.RefName == "" && !opts.RecurseSubmodules && plumbing.IsHash(commit) {
		repo, err = g.fetchShallowCommit(ctx, plumbing.NewHash(commit), cloneOpts)
	}
	shallowCommitClone := repo != nil
	if err == nil && repo == nil {
		repo, err = extgogit.CloneContext(ctx, g.storer, g.worktreeFS, cloneOpts)
	}
	if err != nil {
		if errors.Is(err, transport.ErrEmptyRemoteRepository) || errors.Is(err, transport.ErrRepositoryNotFound) ||
			isRemoteBranchNotFoundErr(err, cloneOpts.ReferenceName.String()) {
			return nil, git.ErrRepositoryNotFound{
				Message: fmt.Sprintf("unable to clone: %s", err),
				URL:     url,
			}
		}
		return nil, fmt.Errorf("unable to clone '%s': %w", url, err)
	}

	w, err := repo.Worktree()
	if err != nil {
		return nil, fmt.Errorf("unable to open repo worktree: %w", err)
	}
	cc, err := repo.CommitObject(plumbing.NewHash(commit))
	if err != nil {
		return nil, fmt.Errorf("unable to resolve commit object for '%s': %w", commit, err)
	}
	err = w.Checkout(&extgogit.CheckoutOptions{
		Hash:                      cc.Hash,
		Force:                     true,
		SparseCheckoutDirectories: opts.SparseCheckoutDirectories,
	})
	if err != nil {
		return nil, fmt.Errorf("unable to checkout commit '%s': %w", commit, err)
	}

	if opts.RefName != "" {
		cloneOpts.ReferenceName = plumbing.ReferenceName(opts.RefName)
	}

	g.repository = repo
	g.shallowCommitClone = shallowCommitClone
	g.sparseCheckoutDirectories = opts.SparseCheckoutDirectories
	return build.CommitWithRef(cc, nil, cloneOpts.ReferenceName)
}

// fetchShallowCommit returns a nil repository when the remote rejects a
// shallow fetch by SHA before writing any objects or refs to the storage.
func (g *Client) fetchShallowCommit(ctx context.Context, hash plumbing.Hash, opts *extgogit.CloneOptions) (*extgogit.Repository, error) {
	if _, err := g.storer.Reference(plumbing.HEAD); !errors.Is(err, plumbing.ErrReferenceNotFound) {
		if err == nil {
			err = extgogit.ErrRepositoryAlreadyExists
		}
		return nil, fmt.Errorf("unable to check repository state before shallow fetch: %w", err)
	}

	const fetchRef = "refs/flux/commit"
	remoteConfig := &config.RemoteConfig{Name: opts.RemoteName, URLs: []string{opts.URL}}
	remote := extgogit.NewRemote(g.storer, remoteConfig)
	if err := remote.FetchContext(ctx, &extgogit.FetchOptions{
		RefSpecs:     []config.RefSpec{config.RefSpec(hash.String() + ":" + fetchRef)},
		Depth:        1,
		Tags:         extgogit.NoTags,
		Auth:         opts.Auth,
		ClientCert:   opts.ClientCert,
		ClientKey:    opts.ClientKey,
		CABundle:     opts.CABundle,
		ProxyOptions: opts.ProxyOptions,
	}); err != nil {
		if errors.Is(err, extgogit.ErrExactSHA1NotSupported) || isShallowCommitRejected(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("unable to shallow fetch commit '%s': %w", hash, err)
	}

	repo, err := extgogit.Init(g.storer, g.worktreeFS)
	if err != nil {
		return nil, fmt.Errorf("unable to initialize shallow repository: %w", err)
	}
	if _, err := repo.CreateRemote(remoteConfig); err != nil {
		return nil, fmt.Errorf("unable to configure shallow repository remote: %w", err)
	}
	if err := g.storer.RemoveReference(fetchRef); err != nil {
		return nil, fmt.Errorf("unable to remove temporary shallow fetch ref: %w", err)
	}
	return repo, nil
}

// go-git flattens upload-pack response errors. Only fall back on policy
// rejections during response decoding, before it writes the shallow boundary
// or starts unpacking objects.
func isShallowCommitRejected(err error) bool {
	message, ok := strings.CutPrefix(err.Error(), "error decoding upload-pack response: ")
	return ok && (strings.Contains(message, "not our ref") ||
		strings.Contains(message, "unadvertised object") || strings.Contains(message, "shallow not supported"))
}

func (g *Client) cloneSemVer(ctx context.Context, url, semverTag string, opts repository.CloneConfig) (*git.Commit, error) {
	verConstraint, err := semver.NewConstraint(semverTag)
	if err != nil {
		return nil, fmt.Errorf("semver parse error: %w", err)
	}

	authMethod, err := transportAuth(g.authOpts, g.useDefaultKnownHosts)
	if err != nil {
		return nil, fmt.Errorf("unable to construct auth method with options: %w", err)
	}
	var depth int
	if opts.ShallowClone {
		depth = 1
	}
	cloneOpts := &extgogit.CloneOptions{
		URL:               url,
		Auth:              authMethod,
		RemoteName:        git.DefaultRemote,
		NoCheckout:        len(opts.SparseCheckoutDirectories) != 0,
		Depth:             depth,
		RecurseSubmodules: recurseSubmodules(opts.RecurseSubmodules),
		Progress:          nil,
		Tags:              extgogit.AllTags,
		ClientCert:        clientCert(g.authOpts),
		ClientKey:         clientKey(g.authOpts),
		CABundle:          caBundle(g.authOpts),
		ProxyOptions:      g.proxy,
	}

	repo, err := extgogit.CloneContext(ctx, g.storer, g.worktreeFS, cloneOpts)
	if err != nil {
		if err == transport.ErrEmptyRemoteRepository || err == transport.ErrRepositoryNotFound {
			return nil, git.ErrRepositoryNotFound{
				Message: fmt.Sprintf("unable to clone: %s", err),
				URL:     url,
			}
		}
		return nil, fmt.Errorf("unable to clone '%s': %w", url, err)
	}

	repoTags, err := repo.Tags()
	if err != nil {
		return nil, fmt.Errorf("unable to list tags: %w", err)
	}

	tags := make(map[string]string)
	tagTimestamps := make(map[string]time.Time)
	if err = repoTags.ForEach(func(t *plumbing.Reference) error {
		revision := plumbing.Revision(t.Name().String())
		hash, err := repo.ResolveRevision(revision)
		if err != nil {
			return fmt.Errorf("unable to resolve tag revision: %w", err)
		}
		commit, err := repo.CommitObject(*hash)
		if err != nil {
			return fmt.Errorf("unable to resolve commit of a tag revision: %w", err)
		}
		tagTimestamps[t.Name().Short()] = commit.Committer.When

		tags[t.Name().Short()] = t.Strings()[1]
		return nil
	}); err != nil {
		return nil, err
	}

	var matchedVersions semver.Collection
	for tag := range tags {
		v, err := version.ParseVersion(tag)
		if err != nil {
			continue
		}
		if !verConstraint.Check(v) {
			continue
		}
		matchedVersions = append(matchedVersions, v)
	}
	if len(matchedVersions) == 0 {
		return nil, fmt.Errorf("no match found for semver: %s", semverTag)
	}

	// Sort versions
	sort.SliceStable(matchedVersions, func(i, j int) bool {
		left := matchedVersions[i]
		right := matchedVersions[j]

		if !left.Equal(right) {
			return left.LessThan(right)
		}

		// Having tag target timestamps at our disposal, we further try to sort
		// versions into a chronological order. This is especially important for
		// versions that differ only by build metadata, because it is not considered
		// a part of the comparable version in Semver
		return tagTimestamps[left.Original()].Before(tagTimestamps[right.Original()])
	})
	v := matchedVersions[len(matchedVersions)-1]
	t := v.Original()

	w, err := repo.Worktree()
	if err != nil {
		return nil, fmt.Errorf("unable to open Git worktree: %w", err)
	}

	tagRef, err := repo.Tag(t)
	if err != nil {
		return nil, fmt.Errorf("unable to find reference for tag '%s': %w", t, err)
	}
	err = w.Checkout(&extgogit.CheckoutOptions{
		Branch:                    tagRef.Name(),
		SparseCheckoutDirectories: opts.SparseCheckoutDirectories,
	})
	if err != nil {
		return nil, fmt.Errorf("unable to checkout tag '%s': %w", t, err)
	}

	head, err := repo.Head()
	if err != nil {
		return nil, fmt.Errorf("unable to resolve HEAD of tag '%s': %w", t, err)
	}
	cc, err := repo.CommitObject(head.Hash())
	if err != nil {
		return nil, fmt.Errorf("unable to resolve commit object for HEAD '%s': %w", head.Hash(), err)
	}

	tagObj, err := repo.TagObject(tagRef.Hash())
	if err != nil && err != plumbing.ErrObjectNotFound {
		return nil, fmt.Errorf("unable to resolve tag object for tag '%s' with hash '%s': %w", t, tagRef.Hash(), err)
	}

	g.repository = repo
	g.sparseCheckoutDirectories = opts.SparseCheckoutDirectories
	return build.CommitWithRef(cc, tagObj, tagRef.Name())
}

func (g *Client) cloneRefName(ctx context.Context, url string, refName string, cloneOpts repository.CloneConfig) (*git.Commit, error) {
	if g.authOpts == nil {
		return nil, fmt.Errorf("unable to checkout repo with an empty set of auth options")
	}
	authMethod, err := transportAuth(g.authOpts, g.useDefaultKnownHosts)
	if err != nil {
		return nil, fmt.Errorf("unable to construct auth method with options: %w", err)
	}
	head, err := g.getRemoteHEAD(ctx, url, plumbing.ReferenceName(refName), authMethod)
	if err != nil {
		return nil, err
	}
	if head == "" {
		return nil, fmt.Errorf("unable to resolve ref '%s' to a specific commit", refName)
	}

	hash := git.ExtractHashFromRevision(head)
	// check if previous revision has changed before attempting to clone
	if lastObserved := git.TransformRevision(cloneOpts.LastObservedCommit); lastObserved != "" {
		if head != "" && head == lastObserved {
			// Construct a non-concrete commit with the existing information.
			c := &git.Commit{
				Reference: refName,
				Hash:      hash,
			}
			return c, nil
		}
	}

	ref := plumbing.ReferenceName(refName)
	if ref.IsBranch() {
		cloneOpts.LastObservedCommit = ""
		return g.cloneBranch(ctx, url, ref.Short(), cloneOpts)
	}
	if ref.IsTag() {
		cloneOpts.LastObservedCommit = ""
		// Remove the tag dereference suffix before calling cloneTag() as it automatically
		// handles annotated tags.
		tagRef := plumbing.ReferenceName(strings.TrimSuffix(refName, tagDereferenceSuffix))
		commit, err := g.cloneTag(ctx, url, tagRef.Short(), cloneOpts)
		if err != nil {
			return nil, err
		}
		commit.Reference = ref.String()
		return commit, nil
	}

	return g.cloneCommit(ctx, url, hash.String(), cloneOpts)
}

func recurseSubmodules(recurse bool) extgogit.SubmoduleRescursivity {
	if recurse {
		return extgogit.DefaultSubmoduleRecursionDepth
	}
	return extgogit.NoRecurseSubmodules
}

func (g *Client) getRemoteHEAD(ctx context.Context, url string, ref plumbing.ReferenceName,
	authMethod transport.AuthMethod,
) (string, error) {
	// ref: https://git-scm.com/docs/git-check-ref-format#_description; point no. 6
	if strings.HasPrefix(ref.String(), "/") || strings.HasSuffix(ref.String(), "/") {
		return "", fmt.Errorf("ref %s is invalid; Git refs cannot begin or end with a slash '/'", ref.String())
	}

	remoteCfg := &config.RemoteConfig{
		Name: git.DefaultRemote,
		URLs: []string{url},
	}
	remote := extgogit.NewRemote(memory.NewStorage(), remoteCfg)
	listOpts := &extgogit.ListOptions{
		Auth:          authMethod,
		ClientCert:    clientCert(g.authOpts),
		ClientKey:     clientKey(g.authOpts),
		CABundle:      caBundle(g.authOpts),
		PeelingOption: extgogit.AppendPeeled,
		ProxyOptions:  g.proxy,
	}
	refs, err := remote.ListContext(ctx, listOpts)
	if err != nil {
		return "", fmt.Errorf("unable to list remote for '%s': %w", url, err)
	}

	head := filterRefs(refs, ref)
	return head, nil
}

// filterRefs searches through the provided list of refs to find a matching ref
// based on the currentRef parameter.
// It returns the matching ref under the following conditions:
// - If currentRef is not a tag, or
// - If currentRef has the tag dereference suffix.
//
// If a matching ref is found in the list but doesn't satisfy the above
// conditions, it attempts to find a ref that is the same as currentRef but
// also has the tag dereference suffix.
// This is necessary because when a tag is annotated, the ref without the
// suffix points to a tag object with its own unique hash.
// However, the goal is to obtain the hash of the commit object that the tag
// points to, which requires dereferencing the tag using the dereference suffix.
// For more information, refer to: https://stackoverflow.com/a/15472310/10745226
//
// If a ref meeting the above requirements cannot be found, it means currentRef
// is a lightweight tag, so the initially found ref is returned.
//
// If it fails to find a matching ref, then an empty string is returned.
func filterRefs(refs []*plumbing.Reference, currentRef plumbing.ReferenceName) string {
	var (
		currentRefStr = currentRef.String()
		fallbackRef   *plumbing.Reference
	)

	for _, ref := range refs {
		if ref.Name().String() == currentRefStr {
			if !currentRef.IsTag() || strings.HasSuffix(currentRefStr, tagDereferenceSuffix) {
				return fmt.Sprintf("%s@%s", currentRefStr, git.Hash(ref.Hash().String()).Digest())
			}
			fallbackRef = ref
		}

		if ref.Name().String() == currentRefStr+tagDereferenceSuffix {
			return fmt.Sprintf("%s@%s", currentRefStr, git.Hash(ref.Hash().String()).Digest())
		}
	}

	if fallbackRef != nil {
		return fmt.Sprintf("%s@%s", currentRefStr, git.Hash(fallbackRef.Hash().String()).Digest())
	}

	return ""
}

func isRemoteBranchNotFoundErr(err error, ref string) bool {
	return strings.Contains(err.Error(), fmt.Sprintf("couldn't find remote ref '%s'", ref))
}
