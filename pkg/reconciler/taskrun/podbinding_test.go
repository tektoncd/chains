/*
Copyright 2026 The Tekton Authors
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

package taskrun

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tektoncd/chains/pkg/chains/annotations"
	"github.com/tektoncd/chains/pkg/chains/objects"
	"github.com/tektoncd/chains/pkg/config"
	"github.com/tektoncd/chains/pkg/test/tekton"
	v1 "github.com/tektoncd/pipeline/pkg/apis/pipeline/v1"
	fakepipelineclient "github.com/tektoncd/pipeline/pkg/client/injection/client/fake"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	fakek8s "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"knative.dev/pkg/apis"
	duckv1 "knative.dev/pkg/apis/duck/v1"
	rtesting "knative.dev/pkg/reconciler/testing"
)

// verifiedFalse is the annotation value written when the pod binding check fails.
const verifiedFalse = "false"

// recordingSigner remembers the annotations of the object it was asked to sign.
type recordingSigner struct {
	signed      bool
	annotations map[string]string
}

func (s *recordingSigner) Sign(_ context.Context, obj objects.TektonObject) error {
	s.signed = true
	s.annotations = obj.GetAnnotations()
	return nil
}

func TestReconciler_VerifyPodBinding(t *testing.T) {
	const (
		ns      = "default"
		trName  = "build"
		trUID   = types.UID("taskrun-uid")
		podName = "build-pod"
	)
	pod := func(owner *metav1.OwnerReference) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: podName, Namespace: ns}}
		if owner != nil {
			p.OwnerReferences = []metav1.OwnerReference{*owner}
		}
		return p
	}
	isController := true
	boundPod := pod(&metav1.OwnerReference{
		APIVersion: "tekton.dev/v1", Kind: "TaskRun", Name: trName, UID: trUID, Controller: &isController,
	})
	otherPod := pod(&metav1.OwnerReference{
		APIVersion: "tekton.dev/v1", Kind: "TaskRun", Name: "other", UID: "other-uid", Controller: &isController,
	})
	// Same name as the TaskRun, but from an earlier TaskRun that was deleted and recreated.
	staleUIDPod := pod(&metav1.OwnerReference{
		APIVersion: "tekton.dev/v1", Kind: "TaskRun", Name: trName, UID: "old-uid", Controller: &isController,
	})
	otherKindPod := pod(&metav1.OwnerReference{
		APIVersion: "batch/v1", Kind: "Job", Name: trName, UID: trUID, Controller: &isController,
	})
	notController := false
	nonControllerPod := pod(&metav1.OwnerReference{
		APIVersion: "tekton.dev/v1", Kind: "TaskRun", Name: trName, UID: trUID, Controller: &notController,
	})

	tests := []struct {
		name         string
		mode         string
		pods         []runtime.Object
		noPodName    bool   // leave status.podName empty
		getErr       error  // returned by the Pod GET
		wantErr      string // substring of the ReconcileKind error, "" for none
		wantSigned   bool
		wantVerified string // value of PodBindingVerifiedAnnotation, "" when unset
		wantChains   string // value of ChainsAnnotation, "" when unset
	}{
		{
			name:       "off ignores a foreign pod",
			mode:       config.VerifyPodBindingOff,
			pods:       []runtime.Object{otherPod},
			wantSigned: true,
		},
		{
			name:       "unset mode skips the check",
			mode:       "",
			pods:       []runtime.Object{otherPod},
			wantSigned: true,
		},
		{
			name:       "warn with the taskrun's pod",
			mode:       config.VerifyPodBindingWarn,
			pods:       []runtime.Object{boundPod},
			wantSigned: true,
		},
		{
			name:         "warn with a missing pod",
			mode:         config.VerifyPodBindingWarn,
			wantSigned:   true,
			wantVerified: verifiedFalse,
		},
		{
			name:         "warn with a foreign pod",
			mode:         config.VerifyPodBindingWarn,
			pods:         []runtime.Object{otherPod},
			wantSigned:   true,
			wantVerified: verifiedFalse,
		},
		{
			name:         "warn with an unowned pod",
			mode:         config.VerifyPodBindingWarn,
			pods:         []runtime.Object{pod(nil)},
			wantSigned:   true,
			wantVerified: verifiedFalse,
		},
		{
			name:         "warn with a pod of an older taskrun with the same name",
			mode:         config.VerifyPodBindingWarn,
			pods:         []runtime.Object{staleUIDPod},
			wantSigned:   true,
			wantVerified: verifiedFalse,
		},
		{
			name:         "warn with a pod controlled by another kind",
			mode:         config.VerifyPodBindingWarn,
			pods:         []runtime.Object{otherKindPod},
			wantSigned:   true,
			wantVerified: verifiedFalse,
		},
		{
			name:         "warn with a non-controller owner reference",
			mode:         config.VerifyPodBindingWarn,
			pods:         []runtime.Object{nonControllerPod},
			wantSigned:   true,
			wantVerified: verifiedFalse,
		},
		{
			name:         "warn without a pod name in the status",
			mode:         config.VerifyPodBindingWarn,
			noPodName:    true,
			wantSigned:   true,
			wantVerified: verifiedFalse,
		},
		{
			name:       "warn returns a pod GET error for a retry",
			mode:       config.VerifyPodBindingWarn,
			pods:       []runtime.Object{boundPod},
			getErr:     errors.New("etcd timeout"),
			wantErr:    "etcd timeout",
			wantSigned: false,
		},
		{
			name:       "block returns a pod GET error without failing the run",
			mode:       config.VerifyPodBindingBlock,
			pods:       []runtime.Object{otherPod},
			getErr:     errors.New("forbidden"),
			wantErr:    "forbidden",
			wantSigned: false,
		},
		{
			name:         "block refuses a pod of an older taskrun with the same name",
			mode:         config.VerifyPodBindingBlock,
			pods:         []runtime.Object{staleUIDPod},
			wantSigned:   false,
			wantVerified: verifiedFalse,
			wantChains:   "failed",
		},
		{
			name:         "block still signs when the pod is gone",
			mode:         config.VerifyPodBindingBlock,
			wantSigned:   true,
			wantVerified: verifiedFalse,
		},
		{
			name:         "block refuses a foreign pod",
			mode:         config.VerifyPodBindingBlock,
			pods:         []runtime.Object{otherPod},
			wantSigned:   false,
			wantVerified: verifiedFalse,
			wantChains:   "failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, _ := rtesting.SetupFakeContext(t)
			ps := fakepipelineclient.Get(ctx)
			tr := &v1.TaskRun{
				ObjectMeta: metav1.ObjectMeta{Name: trName, Namespace: ns, UID: trUID, Annotations: map[string]string{}},
				Status: v1.TaskRunStatus{
					Status: duckv1.Status{
						Conditions: []apis.Condition{{Type: apis.ConditionSucceeded}},
					},
					TaskRunStatusFields: v1.TaskRunStatusFields{PodName: podName},
				},
			}
			if tt.noPodName {
				tr.Status.PodName = ""
			}
			tekton.CreateObject(t, ctx, ps, objects.NewTaskRunObjectV1(tr))

			kube := fakek8s.NewSimpleClientset(tt.pods...)
			if tt.getErr != nil {
				kube.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, tt.getErr
				})
			}
			signer := &recordingSigner{}
			r := &Reconciler{
				TaskRunSigner:     signer,
				Pipelineclientset: ps,
				KubeClientSet:     kube,
			}
			ctx = config.ToContext(ctx, &config.Config{Security: config.SecurityConfig{VerifyPodBinding: tt.mode}})
			err := r.ReconcileKind(ctx, tr)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("ReconcileKind() error = %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("ReconcileKind() error = %v, want one containing %q", err, tt.wantErr)
			}
			if signer.signed != tt.wantSigned {
				t.Errorf("signed = %v, want %v", signer.signed, tt.wantSigned)
			}
			// The signed object is what the provenance is built from, so it must
			// carry the annotation as well.
			if signer.signed {
				if v := signer.annotations[PodBindingVerifiedAnnotation]; v != tt.wantVerified {
					t.Errorf("signed object %s = %q, want %q", PodBindingVerifiedAnnotation, v, tt.wantVerified)
				}
			}

			got, err := ps.TektonV1().TaskRuns(ns).Get(ctx, trName, metav1.GetOptions{})
			if err != nil {
				t.Fatalf("Get() error = %v", err)
			}
			if v := got.Annotations[PodBindingVerifiedAnnotation]; v != tt.wantVerified {
				t.Errorf("%s = %q, want %q", PodBindingVerifiedAnnotation, v, tt.wantVerified)
			}
			if v := got.Annotations[annotations.ChainsAnnotation]; v != tt.wantChains {
				t.Errorf("%s = %q, want %q", annotations.ChainsAnnotation, v, tt.wantChains)
			}
		})
	}
}
