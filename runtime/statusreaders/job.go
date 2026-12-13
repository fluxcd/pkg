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

package statusreaders

import (
	"context"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/engine"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/event"
	kstatusreaders "github.com/fluxcd/cli-utils/pkg/kstatus/polling/statusreaders"
	"github.com/fluxcd/cli-utils/pkg/kstatus/status"
	"github.com/fluxcd/cli-utils/pkg/object"
)

type customJobStatusReader struct {
	genericStatusReader engine.StatusReader
}

// DefaultJobSuspendThreshold is the default duration a suspended Job must
// stay suspended before it is reported as Current. Queueing controllers such
// as Kueue suspend a Job only until it is admitted, usually within seconds,
// so a freshly suspended Job is reported as InProgress instead of finished.
// Jobs suspended on purpose reach Current once this threshold elapses,
// instead of hanging a status wait indefinitely.
const DefaultJobSuspendThreshold = 30 * time.Second

type jobStatusReaderOptions struct {
	suspendThreshold time.Duration
}

// JobStatusReaderOption configures a Job status reader.
type JobStatusReaderOption func(*jobStatusReaderOptions)

// WithSuspendThreshold sets how long a Job must stay suspended before it is
// reported as Current. A threshold of zero restores the previous behaviour
// of reporting every suspended Job as Current immediately.
func WithSuspendThreshold(threshold time.Duration) JobStatusReaderOption {
	return func(o *jobStatusReaderOptions) {
		o.suspendThreshold = threshold
	}
}

func jobStatusReaderOpts(opts []JobStatusReaderOption) jobStatusReaderOptions {
	o := jobStatusReaderOptions{suspendThreshold: DefaultJobSuspendThreshold}
	for _, fn := range opts {
		fn(&o)
	}
	return o
}

func NewCustomJobStatusReader(mapper meta.RESTMapper) engine.StatusReader {
	return NewCustomJobStatusReaderWithOptions(mapper)
}

// NewCustomJobStatusReaderWithOptions returns a Job status reader configured
// with the given options.
func NewCustomJobStatusReaderWithOptions(mapper meta.RESTMapper, opts ...JobStatusReaderOption) engine.StatusReader {
	o := jobStatusReaderOpts(opts)
	genericStatusReader := kstatusreaders.NewGenericStatusReader(mapper, func(u *unstructured.Unstructured) (*status.Result, error) {
		return jobConditionsAt(u, o.suspendThreshold, time.Now())
	})
	return &customJobStatusReader{
		genericStatusReader: genericStatusReader,
	}
}

func (j *customJobStatusReader) Supports(gk schema.GroupKind) bool {
	return gk == batchv1.SchemeGroupVersion.WithKind("Job").GroupKind()
}

func (j *customJobStatusReader) ReadStatus(ctx context.Context, reader engine.ClusterReader, resource object.ObjMetadata) (*event.ResourceStatus, error) {
	return j.genericStatusReader.ReadStatus(ctx, reader, resource)
}

func (j *customJobStatusReader) ReadStatusForObject(ctx context.Context, reader engine.ClusterReader, resource *unstructured.Unstructured) (*event.ResourceStatus, error) {
	return j.genericStatusReader.ReadStatusForObject(ctx, reader, resource)
}

// Ref: https://github.com/kubernetes-sigs/cli-utils/blob/v0.29.4/pkg/kstatus/status/core.go
// Modified to return Current status only when the Job has completed as opposed to when it's in progress.
// A suspended Job is the exception: it reports Current only once it has been
// suspended for at least the suspend threshold, so a Job suspended briefly
// by a queueing controller is still waited on.
func jobConditions(u *unstructured.Unstructured) (*status.Result, error) {
	return jobConditionsAt(u, DefaultJobSuspendThreshold, time.Now())
}

func jobConditionsAt(u *unstructured.Unstructured, suspendThreshold time.Duration, now time.Time) (*status.Result, error) {
	obj := u.UnstructuredContent()

	// Check if the Job is suspended long enough to be treated as finished.
	// A recently suspended Job falls through to the checks below, which
	// report it as InProgress.
	if suspended, found, err := unstructured.NestedBool(obj, "spec", "suspend"); err == nil && found && suspended {
		if permanentlySuspended(obj, suspendThreshold, now) {
			message := "Job is suspended"
			return &status.Result{
				Status:     status.CurrentStatus,
				Message:    message,
				Conditions: []status.Condition{},
			}, nil
		}
	}

	parallelism := status.GetIntField(obj, ".spec.parallelism", 1)
	completions := status.GetIntField(obj, ".spec.completions", parallelism)
	active := status.GetIntField(obj, ".status.active", 0)
	succeeded := status.GetIntField(obj, ".status.succeeded", 0)
	failed := status.GetIntField(obj, ".status.failed", 0)
	startTime := status.GetStringField(obj, ".status.startTime", "")

	objc, err := status.GetObjectWithConditions(obj)
	if err != nil {
		return nil, err
	}
	for _, c := range objc.Status.Conditions {
		switch c.Type {
		case "Complete":
			if c.Status == corev1.ConditionTrue {
				message := fmt.Sprintf("Job Completed. succeeded: %d/%d", succeeded, completions)
				return &status.Result{
					Status:     status.CurrentStatus,
					Message:    message,
					Conditions: []status.Condition{},
				}, nil
			}
		case "Failed":
			message := fmt.Sprintf("Job Failed. failed: %d/%d", failed, completions)
			if c.Status == corev1.ConditionTrue {
				return &status.Result{
					Status:  status.FailedStatus,
					Message: message,
					Conditions: []status.Condition{
						{
							Type:    status.ConditionStalled,
							Status:  corev1.ConditionTrue,
							Reason:  "JobFailed",
							Message: message,
						},
					},
				}, nil
			}
		}
	}

	if startTime == "" {
		message := fmt.Sprintf("Job not started. active: 0/%d", parallelism)
		return &status.Result{
			Status:  status.InProgressStatus,
			Message: message,
			Conditions: []status.Condition{
				{
					Type:    status.ConditionReconciling,
					Status:  corev1.ConditionTrue,
					Reason:  "JobNotStarted",
					Message: message,
				},
			},
		}, nil
	}

	message := fmt.Sprintf("Job in progress. success:%d, active: %d, failed: %d", succeeded, active, failed)
	return &status.Result{
		Status:  status.InProgressStatus,
		Message: message,
		Conditions: []status.Condition{
			{
				Type:    status.ConditionReconciling,
				Status:  corev1.ConditionTrue,
				Reason:  "JobInProgress",
				Message: message,
			},
		},
	}, nil
}

// permanentlySuspended reports whether a suspended Job has already been
// suspended for at least threshold at time now.
func permanentlySuspended(obj map[string]any, threshold time.Duration, now time.Time) bool {
	if threshold <= 0 {
		return true
	}
	since, found := suspensionStart(obj)
	if !found {
		return false
	}
	return now.Sub(since) >= threshold
}

// suspensionStart returns when the current suspension stint began. The
// Suspended condition transition time is preferred because it resets every
// time the Job is suspended again, for example when Kueue preempts a running
// Job, whereas the creation timestamp never resets. The creation timestamp
// is the fallback for Jobs without a Suspended condition yet. If neither is
// available, the second return value is false.
func suspensionStart(obj map[string]any) (time.Time, bool) {
	if conditions, found, err := unstructured.NestedSlice(obj, "status", "conditions"); err == nil && found {
		for _, entry := range conditions {
			condition, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			if condition["type"] != string(batchv1.JobSuspended) || condition["status"] != string(corev1.ConditionTrue) {
				continue
			}
			if v, found, err := unstructured.NestedString(condition, "lastTransitionTime"); err == nil && found {
				if t, err := time.Parse(time.RFC3339, v); err == nil && !t.IsZero() {
					return t, true
				}
			}
		}
	}

	if v, found, err := unstructured.NestedString(obj, "metadata", "creationTimestamp"); err == nil && found {
		if t, err := time.Parse(time.RFC3339, v); err == nil && !t.IsZero() {
			return t, true
		}
	}

	return time.Time{}, false
}

// ComputeJobStatus computes the status of a Kubernetes Job resource.
// It returns a status.Result indicating whether the Job is InProgress, Failed, or Current.
// if the status cannot be determined, it returns Unknown with an error message.
func ComputeJobStatus(u *unstructured.Unstructured) status.Result {
	return ComputeJobStatusWithOptions(u)
}

// ComputeJobStatusWithOptions computes the status of a Kubernetes Job
// resource with the given options applied.
func ComputeJobStatusWithOptions(u *unstructured.Unstructured, opts ...JobStatusReaderOption) status.Result {
	o := jobStatusReaderOpts(opts)
	res, err := jobConditionsAt(u, o.suspendThreshold, time.Now())
	if err != nil {
		return status.Result{
			Status:  status.UnknownStatus,
			Message: fmt.Sprintf("Failed to compute job status: %s", err.Error()),
		}
	}
	return *res
}
