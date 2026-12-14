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

package patch

import (
	"context"
	"errors"
	"testing"

	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kerrors "k8s.io/apimachinery/pkg/util/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/fluxcd/pkg/apis/meta"
	"github.com/fluxcd/pkg/runtime/conditions"
	"github.com/fluxcd/pkg/runtime/conditions/testdata"
)

// TestPatchHelper_StaleReadConflict patches conditions through a client
// whose reads lag behind the API server, like a controller-runtime cache
// while its watch is being re-established. Every attempt to patch the
// conditions gets a conflict, and Patch must return that conflict.
func TestPatchHelper_StaleReadConflict(t *testing.T) {
	g := NewWithT(t)

	obj := &testdata.Fake{
		GenerateName: "test-",
		Namespace:    "default",
	}
	g.Expect(env.Create(ctx, obj)).To(Succeed())
	defer func() {
		g.Expect(env.Delete(ctx, obj)).To(Succeed())
	}()
	key := client.ObjectKeyFromObject(obj)

	// The version that the lagging reader keeps returning.
	stale := obj.DeepCopy()

	// A status write that the lagging reader has not seen yet.
	newer := obj.DeepCopy()
	conditions.MarkTrue(newer, meta.ReconcilingCondition, meta.ProgressingReason, "first patch")
	g.Expect(env.Status().Update(ctx, newer)).To(Succeed())
	g.Expect(newer.ResourceVersion).NotTo(Equal(stale.ResourceVersion))

	direct, err := client.NewWithWatch(env.Config, client.Options{Scheme: env.Scheme()})
	g.Expect(err).NotTo(HaveOccurred())

	staleReads := 0
	c := interceptor.NewClient(direct, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, k client.ObjectKey, o client.Object, opts ...client.GetOption) error {
			if f, ok := o.(*testdata.Fake); ok && k == key {
				staleReads++
				stale.DeepCopyInto(f)
				return nil
			}
			return c.Get(ctx, k, o, opts...)
		},
	})

	cur := stale.DeepCopy()
	patcher, err := NewHelper(cur, c)
	g.Expect(err).NotTo(HaveOccurred())

	conditions.MarkTrue(cur, meta.ReadyCondition, meta.SucceededReason, "second patch")
	err = patcher.Patch(ctx, cur)
	g.Expect(err).To(HaveOccurred())
	g.Expect(staleReads).To(BeNumerically(">", 1), "the conditions patch should have been retried")

	var agg kerrors.Aggregate
	g.Expect(errors.As(err, &agg)).To(BeTrue())
	g.Expect(agg.Errors()).To(HaveLen(1))
	g.Expect(apierrors.IsConflict(agg.Errors()[0])).To(BeTrue(), "got %q, want the conflict error", err)
}
