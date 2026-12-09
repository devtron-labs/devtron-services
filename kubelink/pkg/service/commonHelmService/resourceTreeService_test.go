package commonHelmService

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/devtron-labs/common-lib/k8sResource"
	"github.com/devtron-labs/common-lib/utils/k8s/commonBean"
	"github.com/devtron-labs/kubelink/bean"
	globalConfig "github.com/devtron-labs/kubelink/config"
	client "github.com/devtron-labs/kubelink/grpc"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"k8s.io/client-go/rest"
)

const testNs = "ns1"

type fakeResource struct {
	group, version, resource, kind string
}

func (r fakeResource) groupVersion() string {
	if r.group == "" {
		return r.version
	}
	return r.group + "/" + r.version
}

func (r fakeResource) basePath() string {
	if r.group == "" {
		return "/api/" + r.version
	}
	return "/apis/" + r.group + "/" + r.version
}

// listPath is the namespaced list path of the resource, the key used for request counts.
func (r fakeResource) listPath() string {
	return r.basePath() + "/namespaces/" + testNs + "/" + r.resource
}

var (
	podsRes      = fakeResource{"", "v1", "pods", "Pod"}
	servicesRes  = fakeResource{"", "v1", "services", "Service"}
	endpointsRes = fakeResource{"", "v1", "endpoints", "Endpoints"}
	pvcsRes      = fakeResource{"", "v1", "persistentvolumeclaims", "PersistentVolumeClaim"}
	cmRes        = fakeResource{"", "v1", "configmaps", "ConfigMap"}
	deployRes    = fakeResource{"apps", "v1", "deployments", "Deployment"}
	rsRes        = fakeResource{"apps", "v1", "replicasets", "ReplicaSet"}
	stsRes       = fakeResource{"apps", "v1", "statefulsets", "StatefulSet"}
	hpaRes       = fakeResource{"autoscaling", "v2", "horizontalpodautoscalers", "HorizontalPodAutoscaler"}
	jobRes       = fakeResource{"batch", "v1", "jobs", "Job"}
	cronJobRes   = fakeResource{"batch", "v1", "cronjobs", "CronJob"}
	sliceRes     = fakeResource{"discovery.k8s.io", "v1", "endpointslices", "EndpointSlice"}
	allResources = []fakeResource{podsRes, servicesRes, endpointsRes, pvcsRes, cmRes, deployRes, rsRes, stsRes, hpaRes, jobRes, cronJobRes, sliceRes}
)

// fakeKubeAPI is a minimal API server: discovery, GET and paginated LIST for allResources in one namespace.
type fakeKubeAPI struct {
	mu        sync.Mutex
	objects   map[string][]map[string]interface{} // listPath -> objects, in list order
	requests  map[string]int                      // path without query -> count
	total     int
	failList  map[string]int // listPath -> http status to return
	onRequest func(path string)
}

func newFakeKubeAPI() *fakeKubeAPI {
	return &fakeKubeAPI{objects: map[string][]map[string]interface{}{}, requests: map[string]int{}, failList: map[string]int{}}
}

func (f *fakeKubeAPI) add(r fakeResource, obj map[string]interface{}) {
	f.objects[r.listPath()] = append(f.objects[r.listPath()], obj)
}

func (f *fakeKubeAPI) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[path]
}

func (f *fakeKubeAPI) totalRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.total
}

func (f *fakeKubeAPI) resetCounts() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = map[string]int{}
	f.total = 0
}

func writeJSON(w http.ResponseWriter, code int, body interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func statusBody(code int, reason string) map[string]interface{} {
	return map[string]interface{}{"kind": "Status", "apiVersion": "v1", "status": "Failure", "reason": reason, "code": code, "message": reason}
}

func (f *fakeKubeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests[r.URL.Path]++
	f.total++
	hook := f.onRequest
	f.mu.Unlock()
	if hook != nil {
		hook(r.URL.Path)
	}
	switch {
	case r.URL.Path == "/api":
		writeJSON(w, 200, map[string]interface{}{"kind": "APIVersions", "versions": []string{"v1"},
			"serverAddressByClientCIDRs": []interface{}{map[string]interface{}{"clientCIDR": "0.0.0.0/0", "serverAddress": "127.0.0.1"}}})
		return
	case r.URL.Path == "/apis":
		groups := map[string][]string{}
		var order []string
		for _, res := range allResources {
			if res.group == "" {
				continue
			}
			if _, ok := groups[res.group]; !ok {
				order = append(order, res.group)
			}
			groups[res.group] = appendUnique(groups[res.group], res.version)
		}
		var list []interface{}
		for _, g := range order {
			var versions []interface{}
			for _, v := range groups[g] {
				versions = append(versions, map[string]interface{}{"groupVersion": g + "/" + v, "version": v})
			}
			list = append(list, map[string]interface{}{"name": g, "versions": versions, "preferredVersion": versions[0]})
		}
		writeJSON(w, 200, map[string]interface{}{"kind": "APIGroupList", "apiVersion": "v1", "groups": list})
		return
	}
	for _, res := range allResources {
		if r.URL.Path == res.basePath() {
			var resources []interface{}
			for _, other := range allResources {
				if other.basePath() == res.basePath() {
					resources = append(resources, map[string]interface{}{"name": other.resource, "singularName": strings.ToLower(other.kind),
						"namespaced": true, "kind": other.kind, "verbs": []string{"get", "list"}})
				}
			}
			writeJSON(w, 200, map[string]interface{}{"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": res.groupVersion(), "resources": resources})
			return
		}
		if r.URL.Path == res.listPath() {
			f.serveList(w, r, res)
			return
		}
		if strings.HasPrefix(r.URL.Path, res.listPath()+"/") {
			name := strings.TrimPrefix(r.URL.Path, res.listPath()+"/")
			for _, obj := range f.objects[res.listPath()] {
				if obj["metadata"].(map[string]interface{})["name"] == name {
					withType := deepCopyMap(obj)
					withType["apiVersion"], withType["kind"] = res.groupVersion(), res.kind
					writeJSON(w, 200, withType)
					return
				}
			}
			writeJSON(w, 404, statusBody(404, "NotFound"))
			return
		}
	}
	writeJSON(w, 404, statusBody(404, "NotFound"))
}

func (f *fakeKubeAPI) serveList(w http.ResponseWriter, r *http.Request, res fakeResource) {
	if code, ok := f.failList[res.listPath()]; ok {
		writeJSON(w, code, statusBody(code, "InternalError"))
		return
	}
	items := f.objects[res.listPath()]
	start, _ := strconv.Atoi(r.URL.Query().Get("continue"))
	end := len(items)
	if limit, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && limit > 0 && start+limit < end {
		end = start + limit
	}
	metadata := map[string]interface{}{"resourceVersion": "100"}
	if end < len(items) {
		metadata["continue"] = strconv.Itoa(end)
	}
	page := make([]interface{}, 0, end-start)
	for _, obj := range items[start:end] {
		// real API servers omit apiVersion/kind on list items
		page = append(page, deepCopyMap(obj))
	}
	writeJSON(w, 200, map[string]interface{}{"kind": res.kind + "List", "apiVersion": res.groupVersion(), "metadata": metadata, "items": page})
}

func appendUnique(list []string, v string) []string {
	for _, existing := range list {
		if existing == v {
			return list
		}
	}
	return append(list, v)
}

func deepCopyMap(in map[string]interface{}) map[string]interface{} {
	data, _ := json.Marshal(in)
	out := map[string]interface{}{}
	_ = json.Unmarshal(data, &out)
	return out
}

func meta(name, uid string, labels map[string]interface{}, owner ...map[string]interface{}) map[string]interface{} {
	m := map[string]interface{}{"name": name, "namespace": testNs, "uid": uid, "creationTimestamp": "2026-12-01T10:00:00Z", "resourceVersion": "1"}
	if labels != nil {
		m["labels"] = labels
	}
	if len(owner) > 0 {
		var refs []interface{}
		for _, o := range owner {
			refs = append(refs, o)
		}
		m["ownerReferences"] = refs
	}
	return m
}

func ownerRef(apiVersion, kind, name, uid string) map[string]interface{} {
	return map[string]interface{}{"apiVersion": apiVersion, "kind": kind, "name": name, "uid": uid, "controller": true, "blockOwnerDeletion": true}
}

func podTemplate(app string) map[string]interface{} {
	return map[string]interface{}{
		"metadata": map[string]interface{}{"labels": map[string]interface{}{"app": app}},
		"spec":     map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": app, "image": "nginx:1.27", "ports": []interface{}{map[string]interface{}{"containerPort": 8080}}}}},
	}
}

func deployment(name string, replicas int) map[string]interface{} {
	return map[string]interface{}{
		"metadata": meta(name, "deploy-"+name, map[string]interface{}{"app": name}),
		"spec": map[string]interface{}{"replicas": replicas, "selector": map[string]interface{}{"matchLabels": map[string]interface{}{"app": name}},
			"template": podTemplate(name)},
		"status": map[string]interface{}{"replicas": replicas, "readyReplicas": replicas, "availableReplicas": replicas, "updatedReplicas": replicas, "observedGeneration": 1},
	}
}

func replicaSet(name, deploymentName string, replicas int) map[string]interface{} {
	labels := map[string]interface{}{"app": deploymentName, "pod-template-hash": name}
	return map[string]interface{}{
		"metadata": meta(name, "rs-"+name, labels, ownerRef("apps/v1", "Deployment", deploymentName, "deploy-"+deploymentName)),
		"spec":     map[string]interface{}{"replicas": replicas, "selector": map[string]interface{}{"matchLabels": labels}, "template": podTemplate(deploymentName)},
		"status":   map[string]interface{}{"replicas": replicas, "readyReplicas": replicas, "availableReplicas": replicas},
	}
}

func pod(name string, owner map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"metadata": meta(name, "pod-"+name, map[string]interface{}{"app": "x"}, owner),
		"spec":     map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "app", "image": "nginx:1.27"}}},
		"status": map[string]interface{}{"phase": "Running", "conditions": []interface{}{map[string]interface{}{"type": "Ready", "status": "True"}},
			"containerStatuses": []interface{}{map[string]interface{}{"name": "app", "ready": true, "restartCount": 0, "image": "nginx:1.27", "imageID": "", "state": map[string]interface{}{"running": map[string]interface{}{"startedAt": "2026-12-01T10:00:00Z"}}}}},
	}
}

func simple(name, uid string, owner ...map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{"metadata": meta(name, uid, nil, owner...)}
}

// newFixture builds a namespace shaped like the incident: an app plus many unrelated scaled-to-0 ReplicaSets and pods.
func newFixture() *fakeKubeAPI {
	f := newFakeKubeAPI()
	// app: two deployments with old and current ReplicaSets
	f.add(deployRes, deployment("web", 2))
	f.add(deployRes, deployment("api", 1))
	for _, rs := range []struct {
		name, deploy string
		replicas     int
	}{{"web-a1", "web", 0}, {"web-a2", "web", 0}, {"web-a3", "web", 2}, {"api-b1", "api", 0}, {"api-b2", "api", 1}} {
		f.add(rsRes, replicaSet(rs.name, rs.deploy, rs.replicas))
	}
	f.add(podsRes, pod("web-a3-p1", ownerRef("apps/v1", "ReplicaSet", "web-a3", "rs-web-a3")))
	f.add(podsRes, pod("web-a3-p2", ownerRef("apps/v1", "ReplicaSet", "web-a3", "rs-web-a3")))
	f.add(podsRes, pod("api-b2-p1", ownerRef("apps/v1", "ReplicaSet", "api-b2", "rs-api-b2")))
	// noise from other apps in the same namespace
	for i := 0; i < 25; i++ {
		f.add(rsRes, replicaSet(fmt.Sprintf("other-%02d", i), "other", 0))
	}
	for i := 0; i < 10; i++ {
		f.add(podsRes, pod(fmt.Sprintf("other-pod-%02d", i), ownerRef("apps/v1", "ReplicaSet", "other-live", "rs-other-live")))
	}
	// service: Endpoints have no owner (inferred), EndpointSlice is owned
	f.add(servicesRes, map[string]interface{}{"metadata": meta("web", "svc-web", nil),
		"spec": map[string]interface{}{"type": "ClusterIP", "ports": []interface{}{map[string]interface{}{"port": 80, "targetPort": 8080}}}})
	f.add(endpointsRes, simple("web", "ep-web"))
	f.add(endpointsRes, simple("other", "ep-other"))
	f.add(sliceRes, simple("web-x1", "eps-web", ownerRef("v1", "Service", "web", "svc-web")))
	// statefulset: pods by owner, PVCs inferred from volumeClaimTemplates
	f.add(stsRes, map[string]interface{}{"metadata": meta("db", "sts-db", map[string]interface{}{"app": "db"}),
		"spec": map[string]interface{}{"replicas": 2, "serviceName": "db", "selector": map[string]interface{}{"matchLabels": map[string]interface{}{"app": "db"}},
			"template": podTemplate("db"), "volumeClaimTemplates": []interface{}{map[string]interface{}{"metadata": map[string]interface{}{"name": "data"}}}},
		"status": map[string]interface{}{"replicas": 2, "readyReplicas": 2, "currentReplicas": 2, "updatedReplicas": 2, "currentRevision": "db-1", "updateRevision": "db-1", "observedGeneration": 1}})
	f.add(podsRes, pod("db-0", ownerRef("apps/v1", "StatefulSet", "db", "sts-db")))
	f.add(podsRes, pod("db-1", ownerRef("apps/v1", "StatefulSet", "db", "sts-db")))
	f.add(pvcsRes, simple("data-db-0", "pvc-db-0"))
	f.add(pvcsRes, simple("data-db-1", "pvc-db-1"))
	f.add(pvcsRes, simple("data-other-0", "pvc-other-0"))
	// HPA: mapped to pods, never owns any
	f.add(hpaRes, map[string]interface{}{"metadata": meta("web", "hpa-web", nil),
		"spec": map[string]interface{}{"minReplicas": 1, "maxReplicas": 3, "scaleTargetRef": map[string]interface{}{"apiVersion": "apps/v1", "kind": "Deployment", "name": "web"}}})
	// cronjob -> job -> pod (depth 3)
	f.add(cronJobRes, map[string]interface{}{"metadata": meta("nightly", "cj-nightly", nil),
		"spec": map[string]interface{}{"schedule": "0 0 * * *", "jobTemplate": map[string]interface{}{"spec": map[string]interface{}{"template": podTemplate("nightly")}}}})
	f.add(jobRes, map[string]interface{}{"metadata": meta("nightly-1", "job-nightly-1", nil, ownerRef("batch/v1", "CronJob", "nightly", "cj-nightly")),
		"status": map[string]interface{}{"succeeded": 1, "conditions": []interface{}{map[string]interface{}{"type": "Complete", "status": "True"}}}})
	f.add(podsRes, pod("nightly-1-x", ownerRef("batch/v1", "Job", "nightly-1", "job-nightly-1")))
	f.add(cmRes, simple("web-cm", "cm-web"))
	return f
}

func releaseParents() []*client.ObjectIdentifier {
	return []*client.ObjectIdentifier{
		{Group: "apps", Version: "v1", Kind: "Deployment", Name: "web", Namespace: testNs},
		{Group: "apps", Version: "v1", Kind: "Deployment", Name: "api", Namespace: testNs},
		{Group: "", Version: "v1", Kind: "Service", Name: "web", Namespace: testNs},
		{Group: "apps", Version: "v1", Kind: "StatefulSet", Name: "db", Namespace: testNs},
		{Group: "autoscaling", Version: "v2", Kind: "HorizontalPodAutoscaler", Name: "web", Namespace: testNs},
		{Group: "batch", Version: "v1", Kind: "CronJob", Name: "nightly", Namespace: testNs},
		{Group: "", Version: "v1", Kind: "ConfigMap", Name: "web-cm", Namespace: testNs},
		{Group: "apps", Version: "v1", Kind: "Deployment", Name: "ghost", Namespace: testNs},
	}
}

func newTestTreeService(listCache bool, batchSize int) *ResourceTreeServiceImpl {
	logger := zap.NewNop().Sugar()
	k8sService, err := k8sResource.NewK8sServiceImpl(logger, &k8sResource.ServiceConfig{ChildObjectListingPageSize: 11}, commonBean.GetGvkVsChildGvrAndScope())
	if err != nil {
		panic(err)
	}
	return NewResourceTreeServiceImpl(k8sService, logger, &globalConfig.HelmReleaseConfig{
		BuildNodesBatchSize:                         batchSize,
		FeatChildChildObjectListingPaginationEnable: true,
		FeatResourceTreeChildListCache:              listCache,
	})
}

func restConfigFor(server *httptest.Server) *rest.Config {
	return &rest.Config{Host: server.URL, QPS: 1000, Burst: 1000}
}

func buildTree(t *testing.T, ctx context.Context, svc *ResourceTreeServiceImpl, conf *rest.Config) (*bean.ResourceTreeResponse, error) {
	t.Helper()
	return svc.BuildResourceTreeUsingK8s(ctx, &client.AppDetailRequest{Namespace: testNs}, conf, releaseParents())
}

// treeSummary is an order-independent view of everything the response carries.
func treeSummary(t *testing.T, resp *bean.ResourceTreeResponse) []string {
	t.Helper()
	var lines []string
	for _, node := range resp.Nodes {
		data, err := json.Marshal(node)
		assert.NoError(t, err)
		lines = append(lines, "node "+node.Kind+"/"+node.Name+" "+string(data))
	}
	for _, podMetadata := range resp.PodMetadata {
		data, err := json.Marshal(podMetadata)
		assert.NoError(t, err)
		lines = append(lines, "pod "+podMetadata.Name+" "+string(data))
	}
	sort.Strings(lines)
	return lines
}

func nodeNames(resp *bean.ResourceTreeResponse) []string {
	var names []string
	for _, node := range resp.Nodes {
		names = append(names, node.Kind+"/"+node.Name)
	}
	sort.Strings(names)
	return names
}

func TestResourceTree_ListCacheGivesSameTree(t *testing.T) {
	for _, batchSize := range []int{1, 2, 4} {
		t.Run(fmt.Sprintf("batch-%d", batchSize), func(t *testing.T) {
			fake := newFixture()
			server := httptest.NewServer(fake)
			defer server.Close()
			conf := restConfigFor(server)

			uncached, err := buildTree(t, context.Background(), newTestTreeService(false, batchSize), conf)
			assert.NoError(t, err)
			cached, err := buildTree(t, context.Background(), newTestTreeService(true, batchSize), conf)
			assert.NoError(t, err)
			assert.Equal(t, treeSummary(t, uncached), treeSummary(t, cached))
		})
	}
}

func TestResourceTree_ExpectedNodes(t *testing.T) {
	fake := newFixture()
	server := httptest.NewServer(fake)
	defer server.Close()
	resp, err := buildTree(t, context.Background(), newTestTreeService(true, 2), restConfigFor(server))
	assert.NoError(t, err)
	assert.Equal(t, []string{
		"ConfigMap/web-cm", "CronJob/nightly", "Deployment/api", "Deployment/ghost", "Deployment/web",
		"EndpointSlice/web-x1", "Endpoints/web", "HorizontalPodAutoscaler/web", "Job/nightly-1",
		"PersistentVolumeClaim/data-db-0", "PersistentVolumeClaim/data-db-1",
		"Pod/api-b2-p1", "Pod/db-0", "Pod/db-1", "Pod/nightly-1-x", "Pod/web-a3-p1", "Pod/web-a3-p2",
		"ReplicaSet/api-b1", "ReplicaSet/api-b2", "ReplicaSet/web-a1", "ReplicaSet/web-a2", "ReplicaSet/web-a3",
		"Service/web", "StatefulSet/db",
	}, nodeNames(resp))
	for _, node := range resp.Nodes {
		if node.Kind == "Deployment" && node.Name == "ghost" {
			assert.Equal(t, commonBean.HealthStatusMissing, node.Health.Status)
		}
		if node.Kind == "Endpoints" {
			// inferred owner is added once, not once per lookup
			assert.Len(t, node.Manifest.GetOwnerReferences(), 1)
		}
	}
}

func TestResourceTree_ListCacheListsEachKindOnce(t *testing.T) {
	fake := newFixture()
	server := httptest.NewServer(fake)
	defer server.Close()
	conf := restConfigFor(server)

	_, err := buildTree(t, context.Background(), newTestTreeService(false, 2), conf)
	assert.NoError(t, err)
	before := map[string]int{"rs": fake.count(rsRes.listPath()), "pods": fake.count(podsRes.listPath()), "total": fake.totalRequests()}
	fake.resetCounts()

	_, err = buildTree(t, context.Background(), newTestTreeService(true, 2), conf)
	assert.NoError(t, err)
	after := map[string]int{"rs": fake.count(rsRes.listPath()), "pods": fake.count(podsRes.listPath()), "total": fake.totalRequests()}

	// 30 ReplicaSets and 16 pods with page size 11: 3 and 2 pages per listing
	assert.Equal(t, 3*3, before["rs"], "uncached: one ReplicaSet listing per Deployment, the missing one too")
	assert.Equal(t, 8*2, before["pods"], "uncached: one pod listing per ReplicaSet, StatefulSet, HPA and Job")
	assert.Equal(t, 3, after["rs"], "cached: ReplicaSets listed once")
	assert.Equal(t, 2, after["pods"], "cached: pods listed once")
	assert.Less(t, after["total"], before["total"])
	t.Logf("requests uncached=%v cached=%v", before, after)
}

func TestResourceTree_StopsWhenContextCancelled(t *testing.T) {
	for _, listCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("listCache-%v", listCache), func(t *testing.T) {
			fake := newFixture()
			server := httptest.NewServer(fake)
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var requestsAtCancel int
			var once sync.Once
			fake.onRequest = func(path string) {
				if path == rsRes.listPath() {
					// caller goes away when the first child listing starts
					once.Do(func() {
						requestsAtCancel = fake.totalRequests()
						cancel()
					})
				}
			}
			_, err := buildTree(t, ctx, newTestTreeService(listCache, 2), restConfigFor(server))
			assert.Error(t, err)
			assert.ErrorContains(t, err, "context canceled")
			// at most the in-flight call finishes, nothing new starts
			assert.LessOrEqual(t, fake.totalRequests()-requestsAtCancel, 1)
		})
	}
}

func TestResourceTree_CancelledBeforeStartMakesNoCalls(t *testing.T) {
	fake := newFixture()
	server := httptest.NewServer(fake)
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := buildTree(t, ctx, newTestTreeService(true, 2), restConfigFor(server))
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 0, fake.totalRequests())
}

func TestResourceTree_ListErrorIsReturned(t *testing.T) {
	for _, listCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("listCache-%v", listCache), func(t *testing.T) {
			fake := newFixture()
			fake.failList[podsRes.listPath()] = 500
			server := httptest.NewServer(fake)
			defer server.Close()
			_, err := buildTree(t, context.Background(), newTestTreeService(listCache, 2), restConfigFor(server))
			assert.Error(t, err)
			if listCache {
				// the failed listing is not retried by the other parents of the same build
				assert.Equal(t, 1, fake.count(podsRes.listPath()))
			}
		})
	}
}

func TestResourceTree_MissingChildResourceIsNotAnError(t *testing.T) {
	// EndpointSlice v1beta1 is in the Service mapping but not served, like on k8s >= 1.25
	fake := newFixture()
	server := httptest.NewServer(fake)
	defer server.Close()
	_, err := buildTree(t, context.Background(), newTestTreeService(true, 2), restConfigFor(server))
	assert.NoError(t, err)
	assert.Equal(t, 1, fake.count("/apis/discovery.k8s.io/v1beta1/namespaces/"+testNs+"/endpointslices"))
}

func TestResourceTree_EachBuildListsAgain(t *testing.T) {
	// the cache lives for one build only, so a second build sees new objects
	fake := newFixture()
	server := httptest.NewServer(fake)
	defer server.Close()
	svc := newTestTreeService(true, 2)
	conf := restConfigFor(server)
	first, err := buildTree(t, context.Background(), svc, conf)
	assert.NoError(t, err)
	fake.add(podsRes, pod("web-a3-p3", ownerRef("apps/v1", "ReplicaSet", "web-a3", "rs-web-a3")))
	second, err := buildTree(t, context.Background(), svc, conf)
	assert.NoError(t, err)
	assert.Len(t, second.Nodes, len(first.Nodes)+1)
}

func TestBuildNodes_AppStatusPathUsesListCache(t *testing.T) {
	// helmAppService.getNodes calls BuildNodes without a context or cache
	fake := newFixture()
	server := httptest.NewServer(fake)
	defer server.Close()
	conf := restConfigFor(server)
	svc := newTestTreeService(true, 2)
	manifests, err := svc.getLiveManifestsForGVKList(context.Background(), conf, releaseParents())
	assert.NoError(t, err)
	fake.resetCounts()
	req := NewBuildNodesRequest(NewBuildNodesConfig(conf).WithReleaseNamespace(testNs)).
		WithDesiredOrLiveManifests(manifests...).
		WithBatchWorker(2, zap.NewNop().Sugar())
	resp, err := svc.BuildNodes(req)
	assert.NoError(t, err)
	assert.Len(t, resp.Nodes, 24)
	assert.Equal(t, 3, fake.count(rsRes.listPath()))
	assert.Equal(t, 2, fake.count(podsRes.listPath()))
}

func TestResourceTree_ConcurrentBuildsAreIndependent(t *testing.T) {
	fake := newFixture()
	server := httptest.NewServer(fake)
	defer server.Close()
	conf := restConfigFor(server)
	svc := newTestTreeService(true, 4)
	want, err := buildTree(t, context.Background(), svc, conf)
	assert.NoError(t, err)
	var wg sync.WaitGroup
	results := make([]*bean.ResourceTreeResponse, 6)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = buildTree(t, context.Background(), svc, conf)
		}(i)
	}
	wg.Wait()
	for _, got := range results {
		assert.Equal(t, treeSummary(t, want), treeSummary(t, got))
	}
}

func TestResourceTree_StatefulSetPVCsAcrossPages(t *testing.T) {
	// more PVCs than one page: the matching ones are on the first page
	fake := newFixture()
	for i := 0; i < 12; i++ {
		fake.add(pvcsRes, simple(fmt.Sprintf("zz-other-%02d", i), fmt.Sprintf("pvc-zz-%02d", i)))
	}
	server := httptest.NewServer(fake)
	defer server.Close()
	resp, err := buildTree(t, context.Background(), newTestTreeService(true, 2), restConfigFor(server))
	assert.NoError(t, err)
	assert.Contains(t, nodeNames(resp), "PersistentVolumeClaim/data-db-0")
	assert.Contains(t, nodeNames(resp), "PersistentVolumeClaim/data-db-1")
}
