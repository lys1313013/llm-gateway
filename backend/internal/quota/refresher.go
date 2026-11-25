package quota

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/lys1313013/llm-gateway/backend/internal/db"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
)

// ProviderFetcher is an optional interface a Parser can implement to take
// over the whole request — for formats whose upstream needs more than a
// static "Authorization: Bearer <api_key>" (e.g. refreshable OAuth tokens).
type ProviderFetcher interface {
	FetchProvider(ctx context.Context, f *Fetcher, p models.Provider) (Snapshot, error)
}

// Fetcher owns the quota cache and the HTTP client used to talk to upstreams.
type Fetcher struct {
	Cache *Cache
	HTTP  *http.Client

	// providerLocks serializes per-provider fetches so concurrent refresh
	// passes don't clobber rotated tokens (see chatGPTParser.FetchProvider).
	providerLocks sync.Map // map[int]*sync.Mutex
}

func NewFetcher() *Fetcher {
	return &Fetcher{
		Cache: NewCache(),
		// Transport 为 nil 时用 DefaultTransport，会读取 HTTP_PROXY/
		// HTTPS_PROXY 环境变量——chatgpt.com 这类被墙的上游需要给进程
		// 配代理 env。
		HTTP: &http.Client{Timeout: 8 * time.Second},
	}
}

// lockProvider returns an unlock func holding the per-provider mutex.
func (f *Fetcher) lockProvider(id int) func() {
	mu, _ := f.providerLocks.LoadOrStore(id, &sync.Mutex{})
	m := mu.(*sync.Mutex)
	m.Lock()
	return m.Unlock
}

// global is the process-wide Fetcher, set by InitGlobal in main.
var global *Fetcher

// InitGlobal installs the package-level Fetcher. Must be called once at
// startup before any handler runs.
func InitGlobal(f *Fetcher) { global = f }

// Global returns the Fetcher installed by InitGlobal. Panics if not set.
func Global() *Fetcher {
	if global == nil {
		panic("quota: Global() called before InitGlobal()")
	}
	return global
}

func hasQuotaURL(p models.Provider) bool {
	return p.QuotaURL != nil && *p.QuotaURL != ""
}

func HasConfig(p models.Provider) bool {
	return hasQuotaURL(p) || (UsesOpenAIBilling(p) && p.OpenAIAdminAPIKey != nil && *p.OpenAIAdminAPIKey != "")
}

// Cached returns a snapshot only while the OpenAI credential that produced it is current.
func (f *Fetcher) Cached(p models.Provider) (Snapshot, bool) {
	snap, ok := f.Cache.Get(p.ID)
	if !ok || snap.openAIKeyDigest != openAIKeyDigest(p) {
		return Snapshot{}, false
	}
	return snap, true
}

func openAIKeyDigest(p models.Provider) [sha256.Size]byte {
	if UsesOpenAIBilling(p) && p.OpenAIAdminAPIKey != nil && *p.OpenAIAdminAPIKey != "" {
		return sha256.Sum256([]byte(*p.OpenAIAdminAPIKey))
	}
	return [sha256.Size]byte{}
}

// RefreshOne fetches and caches quota for a single provider. Used both by the
// background refresher and the on-demand POST .../refresh handler.
func (f *Fetcher) RefreshOne(ctx context.Context, p models.Provider) {
	if !HasConfig(p) {
		return
	}
	if UsesOpenAIBilling(p) {
		unlock := f.lockProvider(p.ID)
		defer unlock()
		snap, err := f.fetchOpenAIBilling(ctx, *p.OpenAIAdminAPIKey)
		f.cacheRefresh(p, snap, err)
		return
	}
	if p.QuotaFormat == nil {
		slog.Warn("quota: provider has quota_url but no format", "id", p.ID, "name", p.Name)
		return
	}
	parser := Lookup(*p.QuotaFormat)
	if parser == nil {
		slog.Warn("quota: unknown format, skipping", "id", p.ID, "format", *p.QuotaFormat)
		return
	}

	// Formats with their own credential lifecycle (e.g. chatgpt) manage the
	// whole request themselves and don't need api_key.
	if pf, ok := parser.(ProviderFetcher); ok {
		snap, err := pf.FetchProvider(ctx, f, p)
		f.cacheRefresh(p, snap, err)
		return
	}

	if p.APIKey == nil || *p.APIKey == "" {
		f.Cache.Set(p.ID, Snapshot{
			DisplayType: "",
			LastError:   "api_key 未配置",
			FetchedAt:   time.Now(),
		})
		return
	}

	snap, err := f.fetchAndParse(ctx, *p.QuotaURL, *p.APIKey, parser)
	f.cacheRefresh(p, snap, err)
}

func (f *Fetcher) cacheRefresh(p models.Provider, snap Snapshot, err error) {
	if err != nil {
		slog.Warn("quota: refresh failed", "id", p.ID, "name", p.Name, "err", err)
		// Preserve the previous good snapshot's payload but mark error.
		snap, _ = f.Cached(p)
		snap.LastError = err.Error()
		snap.FetchedAt = time.Now()
	} else {
		slog.Info("quota: refreshed", "id", p.ID, "name", p.Name, "type", snap.DisplayType)
	}
	snap.openAIKeyDigest = openAIKeyDigest(p)
	f.Cache.Set(p.ID, snap)
}

func (f *Fetcher) fetchAndParse(ctx context.Context, url, apiKey string, parser Parser) (Snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Snapshot{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := f.HTTP.Do(req)
	if err != nil {
		return Snapshot{}, fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Snapshot{}, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	body, err := readAllLimited(resp.Body, 1<<20) // 1 MiB
	if err != nil {
		return Snapshot{}, fmt.Errorf("read body: %w", err)
	}
	return parser.Parse(body)
}

// RunRefresher periodically refreshes configured providers until ctx is cancelled.
func (f *Fetcher) RunRefresher(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()

	// Immediate first pass so the cache isn't empty for the first 5 minutes
	// after startup.
	f.refreshAllProviders(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			f.refreshAllProviders(ctx)
		}
	}
}

func (f *Fetcher) refreshAllProviders(ctx context.Context) {
	providers, err := db.GetProviders(ctx)
	if err != nil {
		slog.Error("quota: list providers", "err", err)
		return
	}
	for _, p := range providers {
		// Disabled providers keep their last cached snapshot; manual refresh
		// (RefreshOne) is still allowed so users can check a lapsed plan.
		if p.IsActive {
			f.RefreshOne(ctx, p)
		}
	}
}
