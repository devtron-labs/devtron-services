package k8sInformer

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"testing"

	repository "github.com/devtron-labs/kubelink/pkg/cluster"
	"go.uber.org/zap"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	helmTime "helm.sh/helm/v3/pkg/time"
	coreV1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// encodeHelmRelease mirrors helm's storage driver encoding (json -> gzip -> base64)
func encodeHelmRelease(t *testing.T, rls *release.Release) []byte {
	t.Helper()
	b, err := json.Marshal(rls)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err = w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return []byte(base64.StdEncoding.EncodeToString(buf.Bytes()))
}

func newHelmReleaseSecret(t *testing.T) *coreV1.Secret {
	rls := &release.Release{
		Name:      "demo-app",
		Namespace: "demo-ns",
		Version:   3,
		Info:      &release.Info{Status: release.StatusDeployed, LastDeployed: helmTime.Now()},
		Chart:     &chart.Chart{Metadata: &chart.Metadata{Name: "demo-chart", Version: "1.2.3", AppVersion: "1.0"}},
	}
	return &coreV1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.demo-app.v3", Namespace: "demo-ns"},
		Type:       HELM_RELEASE_SECRET_TYPE,
		Data:       map[string][]byte{"release": encodeHelmRelease(t, rls)},
	}
}

func TestTransformHelmRelease(t *testing.T) {
	impl := &K8sInformerImpl{logger: zap.NewNop().Sugar()}
	cluster := &repository.Cluster{Id: 1, ClusterName: "default_cluster"}

	t.Run("helm release secret is transformed into app detail", func(t *testing.T) {
		out, err := impl.transformHelmRelease(cluster, newHelmReleaseSecret(t))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if _, ok := out.Data["release"]; ok || len(out.Data) != 1 {
			t.Fatalf("expected only the app detail key, got keys %v", keysOf(out.Data))
		}
		appDetail, err := getDeployedAppDetailFromSecretData(out.Data)
		if err != nil {
			t.Fatalf("unexpected error reading app detail: %v", err)
		}
		if appDetail.AppName != "demo-app" || appDetail.ChartName != "demo-chart" || appDetail.ChartVersion != "1.2.3" ||
			appDetail.EnvironmentDetail.Namespace != "demo-ns" || appDetail.EnvironmentDetail.ClusterId != 1 || appDetail.ReleaseStatus != release.StatusDeployed.String() {
			t.Fatalf("unexpected app detail: %+v", appDetail)
		}
	})

	t.Run("already transformed secret is returned unchanged (watch-list replace)", func(t *testing.T) {
		first, err := impl.transformHelmRelease(cluster, newHelmReleaseSecret(t))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		before := string(first.Data[secretKeyAppDetailKey])
		second, err := impl.transformHelmRelease(cluster, first)
		if err != nil {
			t.Fatalf("second transform must not fail, got: %v", err)
		}
		if second != first || string(second.Data[secretKeyAppDetailKey]) != before || len(second.Data) != 1 {
			t.Fatalf("second transform must keep the object as is")
		}
	})

	t.Run("helm release secret without release data still fails", func(t *testing.T) {
		secret := newHelmReleaseSecret(t)
		secret.Data = map[string][]byte{}
		if _, err := impl.transformHelmRelease(cluster, secret); err == nil {
			t.Fatal("expected an error for a helm secret without release data")
		}
	})

	t.Run("non helm secret fails", func(t *testing.T) {
		secret := newHelmReleaseSecret(t)
		secret.Type = coreV1.SecretTypeOpaque
		if _, err := impl.transformHelmRelease(cluster, secret); err == nil {
			t.Fatal("expected an error for a non helm secret")
		}
	})

	t.Run("non secret object fails", func(t *testing.T) {
		if _, err := impl.transformHelmRelease(cluster, &coreV1.ConfigMap{}); err == nil {
			t.Fatal("expected an error for a non secret object")
		}
	})
}

func keysOf(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
