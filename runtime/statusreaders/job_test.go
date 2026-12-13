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
	"testing"
	"time"

	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/fluxcd/cli-utils/pkg/kstatus/status"

	"github.com/fluxcd/pkg/runtime/patch"
)

func Test_jobConditions(t *testing.T) {
	t.Run("job without Complete condition returns InProgress status", func(t *testing.T) {
		g := NewWithT(t)
		job := &batchv1.Job{
			Name:   "job",
			Spec:   batchv1.JobSpec{},
			Status: batchv1.JobStatus{},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result, err := jobConditions(us)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.Status).To(Equal(status.InProgressStatus))
	})

	t.Run("job with Complete condition as True returns Current status", func(t *testing.T) {
		g := NewWithT(t)
		job := &batchv1.Job{
			Name: "job",
			Spec: batchv1.JobSpec{},
			Status: batchv1.JobStatus{
				Conditions: []batchv1.JobCondition{
					{
						Type:   batchv1.JobComplete,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result, err := jobConditions(us)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.Status).To(Equal(status.CurrentStatus))
		g.Expect(result.Message).To(ContainSubstring("Job Completed"))
	})

	t.Run("job suspended past the threshold returns Current status", func(t *testing.T) {
		g := NewWithT(t)
		suspend := true
		suspendedAt := metav1.NewTime(time.Now().Add(-time.Hour))
		job := &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "job",
				CreationTimestamp: suspendedAt,
			},
			Spec: batchv1.JobSpec{
				Suspend: &suspend,
			},
			Status: batchv1.JobStatus{
				Conditions: []batchv1.JobCondition{
					{
						Type:               batchv1.JobSuspended,
						Status:             corev1.ConditionTrue,
						LastTransitionTime: suspendedAt,
					},
				},
			},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result, err := jobConditions(us)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.Status).To(Equal(status.CurrentStatus))
		g.Expect(result.Message).To(Equal("Job is suspended"))
	})

	t.Run("job with Failed condition as True returns Failed status", func(t *testing.T) {
		g := NewWithT(t)
		job := &batchv1.Job{
			Name: "job",
			Spec: batchv1.JobSpec{},
			Status: batchv1.JobStatus{
				Failed: 1,
				Conditions: []batchv1.JobCondition{
					{
						Type:   batchv1.JobFailed,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result, err := jobConditions(us)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.Status).To(Equal(status.FailedStatus))
		g.Expect(result.Message).To(ContainSubstring("Job Failed"))
		g.Expect(result.Conditions).To(HaveLen(1))
		g.Expect(result.Conditions[0].Type).To(Equal(status.ConditionStalled))
		g.Expect(result.Conditions[0].Reason).To(Equal("JobFailed"))
	})

	t.Run("job not started returns InProgress status", func(t *testing.T) {
		g := NewWithT(t)
		parallelism := int32(3)
		job := &batchv1.Job{
			Name: "job",
			Spec: batchv1.JobSpec{
				Parallelism: &parallelism,
			},
			Status: batchv1.JobStatus{},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result, err := jobConditions(us)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.Status).To(Equal(status.InProgressStatus))
		g.Expect(result.Message).To(Equal("Job not started. active: 0/3"))
		g.Expect(result.Conditions).To(HaveLen(1))
		g.Expect(result.Conditions[0].Type).To(Equal(status.ConditionReconciling))
		g.Expect(result.Conditions[0].Reason).To(Equal("JobNotStarted"))
	})

	t.Run("job without status field returns InProgress status", func(t *testing.T) {
		g := NewWithT(t)
		// Create an unstructured Job with no status field at all.
		us := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "batch/v1",
				"kind":       "Job",
				"metadata": map[string]any{
					"name": "job",
				},
				"spec": map[string]any{
					"parallelism": int64(2),
				},
			},
		}
		result, err := jobConditions(us)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.Status).To(Equal(status.InProgressStatus))
		g.Expect(result.Message).To(Equal("Job not started. active: 0/2"))
	})

	t.Run("job in progress returns InProgress status", func(t *testing.T) {
		g := NewWithT(t)
		now := metav1.Now()
		job := &batchv1.Job{
			Name: "job",
			Spec: batchv1.JobSpec{},
			Status: batchv1.JobStatus{
				StartTime: &now,
				Active:    2,
				Succeeded: 1,
				Failed:    1,
			},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result, err := jobConditions(us)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.Status).To(Equal(status.InProgressStatus))
		g.Expect(result.Message).To(Equal("Job in progress. success:1, active: 2, failed: 1"))
		g.Expect(result.Conditions).To(HaveLen(1))
		g.Expect(result.Conditions[0].Type).To(Equal(status.ConditionReconciling))
		g.Expect(result.Conditions[0].Reason).To(Equal("JobInProgress"))
	})
}

func Test_jobConditionsSuspendThreshold(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	suspend := true

	suspendedJob := func(t *testing.T, creation time.Time, suspendedCondition *batchv1.JobCondition) *unstructured.Unstructured {
		t.Helper()
		g := NewWithT(t)
		job := &batchv1.Job{
			Spec: batchv1.JobSpec{
				Suspend: &suspend,
			},
		}
		if !creation.IsZero() {
			job.CreationTimestamp = metav1.NewTime(creation)
		}
		if suspendedCondition != nil {
			job.Status.Conditions = []batchv1.JobCondition{*suspendedCondition}
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		return us
	}
	suspendedAt := func(at time.Time) *batchv1.JobCondition {
		return &batchv1.JobCondition{
			Type:               batchv1.JobSuspended,
			Status:             corev1.ConditionTrue,
			LastTransitionTime: metav1.NewTime(at),
		}
	}

	tests := []struct {
		name string
		job  func(t *testing.T) *unstructured.Unstructured
		want status.Status
	}{
		{
			name: "recently suspended old job returns InProgress",
			job: func(t *testing.T) *unstructured.Unstructured {
				return suspendedJob(t, now.Add(-48*time.Hour), suspendedAt(now.Add(-time.Second)))
			},
			want: status.InProgressStatus,
		},
		{
			name: "suspended just below the threshold returns InProgress",
			job: func(t *testing.T) *unstructured.Unstructured {
				return suspendedJob(t, now.Add(-48*time.Hour), suspendedAt(now.Add(-29*time.Second)))
			},
			want: status.InProgressStatus,
		},
		{
			name: "suspended exactly at the threshold returns Current",
			job: func(t *testing.T) *unstructured.Unstructured {
				return suspendedJob(t, now.Add(-48*time.Hour), suspendedAt(now.Add(-30*time.Second)))
			},
			want: status.CurrentStatus,
		},
		{
			name: "long suspended job returns Current",
			job: func(t *testing.T) *unstructured.Unstructured {
				return suspendedJob(t, now.Add(-48*time.Hour), suspendedAt(now.Add(-time.Hour)))
			},
			want: status.CurrentStatus,
		},
		{
			name: "no suspended condition falls back to creation timestamp",
			job: func(t *testing.T) *unstructured.Unstructured {
				return suspendedJob(t, now.Add(-time.Hour), nil)
			},
			want: status.CurrentStatus,
		},
		{
			name: "no condition and no creation timestamp returns InProgress",
			job: func(t *testing.T) *unstructured.Unstructured {
				return suspendedJob(t, time.Time{}, nil)
			},
			want: status.InProgressStatus,
		},
		{
			name: "suspended condition in the future returns InProgress",
			job: func(t *testing.T) *unstructured.Unstructured {
				return suspendedJob(t, now.Add(-48*time.Hour), suspendedAt(now.Add(5*time.Second)))
			},
			want: status.InProgressStatus,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)
			result, err := jobConditionsAt(tt.job(t), DefaultJobSuspendThreshold, now)
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(result.Status).To(Equal(tt.want))
		})
	}

	t.Run("zero threshold returns Current immediately", func(t *testing.T) {
		g := NewWithT(t)
		us := suspendedJob(t, now, suspendedAt(now))
		result, err := jobConditionsAt(us, 0, now)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.Status).To(Equal(status.CurrentStatus))
	})
}

func Test_ComputeJobStatus(t *testing.T) {
	t.Run("returns Unknown status when jobConditions fails", func(t *testing.T) {
		g := NewWithT(t)
		// Create an unstructured object with invalid conditions to trigger an error.
		us := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "batch/v1",
				"kind":       "Job",
				"metadata": map[string]any{
					"name": "job",
				},
				"status": map[string]any{
					// Invalid conditions type (string instead of array) to trigger error.
					"conditions": "invalid",
				},
			},
		}
		result := ComputeJobStatus(us)
		g.Expect(result.Status).To(Equal(status.UnknownStatus))
		g.Expect(result.Message).To(ContainSubstring("Failed to compute job status"))
	})

	t.Run("returns result from jobConditions on success", func(t *testing.T) {
		g := NewWithT(t)
		job := &batchv1.Job{
			Name: "job",
			Spec: batchv1.JobSpec{},
			Status: batchv1.JobStatus{
				Conditions: []batchv1.JobCondition{
					{
						Type:   batchv1.JobComplete,
						Status: corev1.ConditionTrue,
					},
				},
			},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result := ComputeJobStatus(us)
		g.Expect(result.Status).To(Equal(status.CurrentStatus))
		g.Expect(result.Message).To(ContainSubstring("Job Completed"))
	})

	t.Run("recently suspended job returns InProgress by default", func(t *testing.T) {
		g := NewWithT(t)
		suspend := true
		job := &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "job",
				CreationTimestamp: metav1.Now(),
			},
			Spec: batchv1.JobSpec{
				Suspend: &suspend,
			},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result := ComputeJobStatus(us)
		g.Expect(result.Status).To(Equal(status.InProgressStatus))
	})

	t.Run("zero suspend threshold returns Current for a recently suspended job", func(t *testing.T) {
		g := NewWithT(t)
		suspend := true
		job := &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "job",
				CreationTimestamp: metav1.Now(),
			},
			Spec: batchv1.JobSpec{
				Suspend: &suspend,
			},
		}
		us, err := patch.ToUnstructured(job)
		g.Expect(err).ToNot(HaveOccurred())
		result := ComputeJobStatusWithOptions(us, WithSuspendThreshold(0))
		g.Expect(result.Status).To(Equal(status.CurrentStatus))
		g.Expect(result.Message).To(Equal("Job is suspended"))
	})
}
