package adaptor

import (
	"github.com/devtron-labs/ci-runner/helper"
	"github.com/devtron-labs/ci-runner/util"
)

func NewCiCompleteEvent(ciRequest *helper.CommonWorkflowRequest) *helper.CiCompleteEvent {
	event := &helper.CiCompleteEvent{
		CiProjectDetails:              withoutGitCredentials(ciRequest.CiProjectDetails),
		PipelineId:                    ciRequest.PipelineId,
		PipelineName:                  ciRequest.PipelineName,
		DataSource:                    util.ArtifactSourceType,
		WorkflowId:                    ciRequest.WorkflowId,
		TriggeredBy:                   ciRequest.TriggeredBy,
		AppName:                       ciRequest.AppName,
		PluginRegistryArtifactDetails: ciRequest.RegistryDestinationImageMap,
		PluginArtifactStage:           ciRequest.PluginArtifactStage,
		IsScanEnabled:                 ciRequest.ScanEnabled,
		MaterialType:                  util.ArtifactMaterialType,
		DockerRegistryId:              ciRequest.DockerRegistryId,
	}
	return event
}

func NewCdCompleteEvent(cdRequest *helper.CommonWorkflowRequest, isFailed bool) *helper.CdStageCompleteEvent {
	event := &helper.CdStageCompleteEvent{
		CiProjectDetails:              withoutGitCredentials(cdRequest.CiProjectDetails),
		CdPipelineId:                  cdRequest.CdPipelineId,
		WorkflowId:                    cdRequest.WorkflowId,
		WorkflowRunnerId:              cdRequest.WorkflowRunnerId,
		CiArtifactDTO:                 cdRequest.CiArtifactDTO,
		TriggeredBy:                   cdRequest.TriggeredBy,
		PluginRegistryArtifactDetails: cdRequest.RegistryDestinationImageMap,
		PluginArtifactStage:           cdRequest.PluginArtifactStage,
		IsFailed:                      isFailed,
	}
	return event
}

// withoutGitCredentials copies the materials with credentials cleared (consumers never read gitOptions); the request is not modified.
func withoutGitCredentials(ciProjectDetails []helper.CiProjectDetails) []helper.CiProjectDetails {
	if ciProjectDetails == nil {
		return nil
	}
	sanitized := make([]helper.CiProjectDetails, len(ciProjectDetails))
	copy(sanitized, ciProjectDetails)
	for i := range sanitized {
		sanitized[i].GitOptions.UserName = ""
		sanitized[i].GitOptions.Password = ""
		sanitized[i].GitOptions.AccessToken = ""
		sanitized[i].GitOptions.SshPrivateKey = ""
		sanitized[i].GitOptions.TlsKey = ""
	}
	return sanitized
}
