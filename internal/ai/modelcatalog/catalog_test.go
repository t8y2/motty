package modelcatalog

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestCatalogRefresh(t *testing.T) {
	var hits atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) > 1 {
			fmt.Fprint(w, "broken")
			return
		}
		fmt.Fprint(w, `{"openai":{"models":{"m":{"limit":{"context":128000,"output":4096},"cost":{"input":1.25}}}}}`)
	}))
	defer s.Close()
	c := New(t.TempDir())
	c.url = s.URL
	for i := 0; i < 3; i++ {
		if i == 2 {
			c.updated = time.Now().Add(-25 * time.Hour)
		}
		d, e := c.Refresh(context.Background())
		if (e != nil) != (i == 2) || d["openai"].Models["m"].Limit.Context != 128000 {
			t.Fatal(d, e)
		}
	}
	if hits.Load() != 2 {
		t.Fatal(hits.Load())
	}
}

func TestCatalogDiskCacheAndMapping(t *testing.T) {
	c := New(t.TempDir())
	raw := []byte(`{"zhipuai":{"api":"https://open.bigmodel.cn/api/paas/v4","models":{"glm":{"limit":{"context":128000,"input":96000,"output":32000},"cost":{"input":1,"output":2,"tiers":[{"tier":{"type":"context","size":32000},"input":3,"output":4}]}}}}}`)
	if e := os.WriteFile(c.path, raw, 0600); e != nil {
		t.Fatal(e)
	}
	c.url = "invalid" // A fresh cache should not require a network request.
	d, e := c.Refresh(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	id := d.Provider("https://open.bigmodel.cn/api/paas/v4/", "custom")
	if id != "zhipuai" || d.Provider("https://open.bigmodel.cn/api/coding/paas/v4", "custom") != "" {
		t.Fatal(id)
	}
	free := json.Number("0")
	v := Overrides{}
	v.Limit.Context = 8192
	v.Cost.Input = &free
	m := Resolve(d, id, "glm", v)
	if m.Limit.Input != 8192 || m.Limit.Output != 8192 {
		t.Fatal(m)
	}
	p := m.Cost.At(33000)
	if *p.Input != "0" || *p.Output != "4" {
		t.Fatal(p)
	}
	if *d[id].Models["glm"].Cost.At(33000).Input != "3" {
		t.Fatal("catalog mutated")
	}
}

func TestCatalogUnavailableAllowsManualLimits(t *testing.T) {
	c := New(t.TempDir())
	c.url = "invalid"
	d, err := c.Refresh(context.Background())
	if err == nil || d != nil {
		t.Fatal(d, err)
	}
	v := Overrides{}
	v.Limit.Context = 8192
	if got := Resolve(d, "custom", "alias", v); got.Limit.Context != 8192 {
		t.Fatal(got)
	}
}

func TestStaleCatalogCanBeUsedBeforeNetworkRefresh(t *testing.T) {
	c := New(t.TempDir())
	if err := os.WriteFile(c.path, []byte(`{"lab":{"models":{"m":{"cost":{"input":0.3,"output":1.2}}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(c.path, old, old); err != nil {
		t.Fatal(err)
	}
	c.url = "invalid"
	d, err := c.LoadCached()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := d.ModelPrices("m")
	if !ok || p.Input == nil || *p.Input != "0.3" {
		t.Fatalf("cached price: %+v", p)
	}
	if refreshed, err := c.Refresh(context.Background()); err == nil || len(refreshed) == 0 {
		t.Fatal("failed refresh lost cached data")
	}
}
