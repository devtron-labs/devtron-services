package executor

import (
	"bytes"
	"context"
	"log"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	cicxt "github.com/devtron-labs/ci-runner/executor/context"
	"github.com/devtron-labs/ci-runner/util"
)

// recordingCmdExecutor records commands instead of running docker.
type recordingCmdExecutor struct{ cmds []*exec.Cmd }

func (r *recordingCmdExecutor) RunCommand(_ cicxt.CiContext, cmd *exec.Cmd) error {
	r.cmds = append(r.cmds, cmd)
	return nil
}

func (r *recordingCmdExecutor) RunCommandWithCtx(_ cicxt.CiContext, cmd *exec.Cmd) error {
	r.cmds = append(r.cmds, cmd)
	return nil
}

func readEnvFile(t *testing.T, path string) map[string]string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read env file: %v", err)
	}
	envs := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(content)), util.NewLineChar) {
		key, value, _ := strings.Cut(line, "=")
		envs[key] = value
	}
	return envs
}

func TestRunScriptsInDockerLogsEnvKeysOnly(t *testing.T) {
	envInputVars := map[string]string{
		"CI_CD_EVENT":     `{"commonWorkflowRequest":{"ciProjectDetails":[{"gitOptions":{"password":"secret-git-pat"}}]}}`,
		"DOCKER_PASSWORD": "secret-docker-pwd",
		"KIND":            "TEST",
	}
	conf := &executionConf{
		Script: "echo hi", EnvInputVars: envInputVars, DockerImage: "alpine:3",
		command: "/bin/sh", args: []string{"-c", "echo hi"},
		scriptFileName: "stage-1", workDirectory: t.TempDir(),
	}
	cmdExecutor := &recordingCmdExecutor{}
	stageExecutor := NewStageExecutorImpl(cmdExecutor, NewScriptExecutorImpl(cmdExecutor))

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	if _, err := RunScriptsInDocker(cicxt.BuildCiContext(context.Background(), true), stageExecutor, conf); err != nil {
		t.Fatalf("RunScriptsInDocker: %v", err)
	}

	if !strings.Contains(logs.String(), "EnvInputVars keys [CI_CD_EVENT DOCKER_PASSWORD KIND]") {
		t.Errorf("env keys not logged, logs: %s", logs.String())
	}
	for _, secret := range []string{"secret-git-pat", "secret-docker-pwd"} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("log contains env value %q", secret)
		}
	}
	// the step container must still receive every value through the env file
	if got := readEnvFile(t, conf.EnvInputFileName); !reflect.DeepEqual(got, envInputVars) {
		t.Errorf("env file passed to the container changed:\n got  %v\n want %v", got, envInputVars)
	}
	if len(cmdExecutor.cmds) != 1 {
		t.Fatalf("expected one docker run, got %d", len(cmdExecutor.cmds))
	}
	runScript, err := os.ReadFile(conf.RunCommandFileName)
	if err != nil || !strings.Contains(string(runScript), "--env-file "+conf.EnvInputFileName) {
		t.Errorf("docker run does not use the env file: %s (err %v)", runScript, err)
	}
}
