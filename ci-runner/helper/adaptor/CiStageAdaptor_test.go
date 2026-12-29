package adaptor

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/devtron-labs/ci-runner/helper"
)

var secretValues = []string{"secret-user", "secret-password", "secret-token", "secret-ssh-key", "secret-tls-key"}

func materialsWithCredentials() []helper.CiProjectDetails {
	return []helper.CiProjectDetails{
		{
			GitRepository: "https://github.com/acme/app.git", FetchSubmodules: true, MaterialName: "1-app",
			CheckoutPath: "./", CommitHash: "abc123", GitTag: "v1.0.0", CommitTime: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC),
			SourceType: helper.SOURCE_TYPE_BRANCH_FIXED, SourceValue: "main", Type: "SOURCE_TYPE_BRANCH_FIXED",
			Message: "commit msg", Author: "dev <dev@acme.io>", CloningMode: "SHALLOW",
			GitOptions: helper.GitOptions{
				UserName: "secret-user", Password: "secret-password", AccessToken: "secret-token",
				SshPrivateKey: "secret-ssh-key", TlsKey: "secret-tls-key", TlsCert: "public-cert", CaCert: "public-ca",
				AuthMode: helper.AUTH_MODE_USERNAME_PASSWORD, EnableTLSVerification: true,
			},
		},
		{
			GitRepository: "git@github.com:acme/lib.git", MaterialName: "2-lib", CheckoutPath: "./lib", CommitHash: "def456",
			SourceType: helper.SOURCE_TYPE_WEBHOOK, SourceValue: `{"eventId":1}`,
			WebhookData: helper.WebhookData{Id: 7, EventActionType: "merged", Data: map[string]string{"target branch name": "main"}},
			GitOptions:  helper.GitOptions{SshPrivateKey: "secret-ssh-key", AuthMode: "SSH"},
		},
	}
}

// expectedEventMaterials is the request materials with only the credential fields cleared.
func expectedEventMaterials() []helper.CiProjectDetails {
	expected := materialsWithCredentials()
	for i := range expected {
		expected[i].GitOptions.UserName = ""
		expected[i].GitOptions.Password = ""
		expected[i].GitOptions.AccessToken = ""
		expected[i].GitOptions.SshPrivateKey = ""
		expected[i].GitOptions.TlsKey = ""
	}
	return expected
}

func assertNoSecrets(t *testing.T, event any) {
	t.Helper()
	body, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	for _, secret := range secretValues {
		if strings.Contains(string(body), secret) {
			t.Errorf("event JSON contains credential %q", secret)
		}
	}
}

func TestCompletionEventsDropGitCredentials(t *testing.T) {
	builders := map[string]func(*helper.CommonWorkflowRequest) any{
		"ci complete event": func(r *helper.CommonWorkflowRequest) any { return NewCiCompleteEvent(r) },
		"cd stage complete event": func(r *helper.CommonWorkflowRequest) any {
			return NewCdCompleteEvent(r, false)
		},
	}
	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			request := &helper.CommonWorkflowRequest{CiProjectDetails: materialsWithCredentials()}
			event := build(request)

			var got []helper.CiProjectDetails
			switch e := event.(type) {
			case *helper.CiCompleteEvent:
				got = e.CiProjectDetails
			case *helper.CdStageCompleteEvent:
				got = e.CiProjectDetails
			}
			if !reflect.DeepEqual(got, expectedEventMaterials()) {
				t.Errorf("event materials differ beyond credentials:\n got  %+v\n want %+v", got, expectedEventMaterials())
			}
			if !reflect.DeepEqual(request.CiProjectDetails, materialsWithCredentials()) {
				t.Errorf("request materials were modified, git clone would lose credentials: %+v", request.CiProjectDetails)
			}
			assertNoSecrets(t, event)
		})
	}
}

func TestCompletionEventsKeepNilAndEmptyMaterials(t *testing.T) {
	if got := NewCiCompleteEvent(&helper.CommonWorkflowRequest{}).CiProjectDetails; got != nil {
		t.Errorf("nil materials should stay nil, got %#v", got)
	}
	got := NewCdCompleteEvent(&helper.CommonWorkflowRequest{CiProjectDetails: []helper.CiProjectDetails{}}, true).CiProjectDetails
	if got == nil || len(got) != 0 {
		t.Errorf("empty materials should stay empty and non-nil, got %#v", got)
	}
}

func TestCompletionEventsKeepOtherFields(t *testing.T) {
	request := &helper.CommonWorkflowRequest{
		PipelineId: 1, PipelineName: "build", WorkflowId: 11, TriggeredBy: 3, AppName: "app",
		ScanEnabled: true, DockerRegistryId: "reg", CdPipelineId: 4, WorkflowRunnerId: 5,
		RegistryDestinationImageMap: map[string][]string{"reg": {"img:1"}},
	}
	ci := NewCiCompleteEvent(request)
	if ci.PipelineId != 1 || ci.PipelineName != "build" || ci.WorkflowId != 11 || ci.TriggeredBy != 3 ||
		ci.AppName != "app" || !ci.IsScanEnabled || ci.DockerRegistryId != "reg" ||
		!reflect.DeepEqual(ci.PluginRegistryArtifactDetails, request.RegistryDestinationImageMap) {
		t.Errorf("ci complete event fields changed: %+v", ci)
	}
	cd := NewCdCompleteEvent(request, true)
	if cd.CdPipelineId != 4 || cd.WorkflowRunnerId != 5 || cd.TriggeredBy != 3 || !cd.IsFailed ||
		!reflect.DeepEqual(cd.PluginRegistryArtifactDetails, request.RegistryDestinationImageMap) {
		t.Errorf("cd stage complete event fields changed: %+v", cd)
	}
}
