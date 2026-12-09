package k8sResource

import (
	"context"
	"sync"

	k8sUtils "github.com/devtron-labs/common-lib/utils/k8s"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ChildObjectsListCache keeps one listing per child resource and namespace for a single resource tree build,
// so a child kind is listed once per build instead of once per parent. Safe for concurrent use.
type ChildObjectsListCache struct {
	mu      sync.Mutex
	entries map[childObjectsListKey]*childObjectsListEntry
}

func NewChildObjectsListCache() *ChildObjectsListCache {
	return &ChildObjectsListCache{entries: make(map[childObjectsListKey]*childObjectsListEntry)}
}

type childObjectsListKey struct {
	gvr       schema.GroupVersionResource
	namespace string
}

type childObjectsListEntry struct {
	once  sync.Once
	items []*resolvedChildObject
	err   error
}

// resolvedChildObject is a listed object with its owner references resolved once. It is shared, never mutate it.
type resolvedChildObject struct {
	object             *unstructured.Unstructured
	isInferredParentOf func(k8sUtils.ResourceKey) bool
}

// getOrList runs list once per key; concurrent callers for the same key wait for that one listing.
func (c *ChildObjectsListCache) getOrList(key childObjectsListKey, list func() ([]*resolvedChildObject, error)) ([]*resolvedChildObject, error) {
	c.mu.Lock()
	entry, ok := c.entries[key]
	if !ok {
		entry = &childObjectsListEntry{}
		c.entries[key] = entry
	}
	c.mu.Unlock()
	entry.once.Do(func() {
		entry.items, entry.err = list()
	})
	return entry.items, entry.err
}

type ChildObjectsOption func(*childObjectsOptions)

type childObjectsOptions struct {
	ctx       context.Context
	listCache *ChildObjectsListCache
}

// WithChildObjectsContext makes the child listing calls stop when ctx is cancelled.
func WithChildObjectsContext(ctx context.Context) ChildObjectsOption {
	return func(opts *childObjectsOptions) {
		if ctx != nil {
			opts.ctx = ctx
		}
	}
}

// WithChildObjectsListCache reuses child listings across parents; a nil cache keeps the per-parent listing.
func WithChildObjectsListCache(cache *ChildObjectsListCache) ChildObjectsOption {
	return func(opts *childObjectsOptions) {
		opts.listCache = cache
	}
}

func newChildObjectsOptions(opts ...ChildObjectsOption) *childObjectsOptions {
	options := &childObjectsOptions{ctx: context.Background()}
	for _, opt := range opts {
		if opt != nil {
			opt(options)
		}
	}
	return options
}
