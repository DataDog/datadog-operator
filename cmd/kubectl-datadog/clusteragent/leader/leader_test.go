// Unless explicitly stated otherwise all files in this repository are licensed
// under the Apache License Version 2.0.
// This product includes software developed at Datadog (https://www.datadoghq.com/).
// Copyright 2016-present Datadog, Inc.

package leader

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	fakediscovery "k8s.io/client-go/discovery/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	clienttesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		ddaName string
		output  string
		wantErr bool
		wantDDA string
	}{
		{name: "dda name from args", args: []string{"datadog-agent"}, wantDDA: "datadog-agent"},
		{name: "dda name from flag", ddaName: "foo", wantDDA: "foo"},
		{name: "missing dda name", wantErr: true},
		{name: "output name", args: []string{"datadog-agent"}, output: "name", wantDDA: "datadog-agent"},
		{name: "unsupported output", args: []string{"datadog-agent"}, output: "json", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := &options{args: tt.args, DDAName: tt.ddaName, Output: tt.output}
			err := o.validate()
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantDDA, o.DDAName)
		})
	}
}

func TestRun(t *testing.T) {
	const ns = "datadog"
	holder := "datadog-cluster-agent-abc"

	lease := &coordv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: "datadog-agent-leader-election", Namespace: ns},
		Spec:       coordv1.LeaseSpec{HolderIdentity: &holder},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "datadog-agent-leader-election",
			Namespace:   ns,
			Annotations: map[string]string{"control-plane.alpha.kubernetes.io/leader": `{"holderIdentity":"` + holder + `"}`},
		},
	}

	tests := []struct {
		name          string
		objs          []client.Object
		leaseSupport  bool
		output        string
		wantOut       string
		wantErrOutHas string
	}{
		{
			name:          "lease with name output",
			objs:          []client.Object{lease},
			leaseSupport:  true,
			output:        "name",
			wantOut:       holder + "\n",
			wantErrOutHas: "Using lease for leader election",
		},
		{
			name:          "configmap with name output",
			objs:          []client.Object{cm},
			output:        "name",
			wantOut:       holder + "\n",
			wantErrOutHas: "Using ConfigMap for leader election",
		},
		{
			name:         "lease with default output",
			objs:         []client.Object{lease},
			leaseSupport: true,
			wantOut:      "Using lease for leader election\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := runtime.NewScheme()
			require.NoError(t, clientgoscheme.AddToScheme(s))

			disco := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{}}
			if tt.leaseSupport {
				disco.Resources = []*metav1.APIResourceList{{GroupVersion: "coordination.k8s.io/v1"}}
			}

			streams, _, out, errOut := genericclioptions.NewTestIOStreams()
			o := &options{IOStreams: streams, DDAName: "datadog-agent", Output: tt.output}
			o.Client = fake.NewClientBuilder().WithScheme(s).WithObjects(tt.objs...).Build()
			o.DiscoveryClient = disco
			o.UserNamespace = ns

			cmd := &cobra.Command{}
			cmd.SetOut(errOut)
			cmd.SetErr(errOut)

			require.NoError(t, o.run(cmd))
			assert.Equal(t, tt.wantOut, out.String())
			assert.Contains(t, errOut.String(), tt.wantErrOutHas)
		})
	}
}
