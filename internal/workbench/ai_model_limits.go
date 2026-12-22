package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/modelcatalog"
	"motty/internal/ai/store"
)

type aiCatalog struct {
	cache *modelcatalog.Cache
	data  modelcatalog.Catalog
	busy  bool
	last  time.Time
}
type aiLimitsForm struct {
	tab     int
	mapping string // Preserve mappings saved by older versions.
	values  [7]text.Editor
	fields  [7]ui.Field
	invalid bool
}

func (s *State) refreshAICatalog() {
	c := &s.ai.catalog
	if s.options.Post == nil {
		return
	}
	if c.busy || time.Since(c.last) < time.Minute {
		return
	}
	if c.cache == nil {
		path := s.options.AIStorePath
		if path == "" {
			path = s.options.StatePath
		}
		if path == "" {
			return
		}
		c.cache = modelcatalog.New(filepath.Dir(path))
	}
	c.busy = true
	cache := c.cache
	c.last = time.Now()
	invalidate := s.options.Invalidate
	go func() {
		// Publish the local catalog before a potentially slow network request.
		if d, err := cache.LoadCached(); err == nil && d != nil {
			s.aiPostWithInvalidator(func(st *State) {
				st.ai.catalog.data = d
				st.updateAIMeter()
			}, invalidate)
		}
		d, _ := cache.Refresh(context.Background())
		s.aiPostWithInvalidator(func(st *State) {
			c := &st.ai.catalog
			c.busy = false
			if d != nil {
				c.data = d
				st.updateAIMeter()
			}
		}, invalidate)
	}()
}

func (s *State) modelLimits(p store.Provider, name string) (modelcatalog.Model, error) {
	if s.ai.store == nil || store.IsCLIKind(p.Kind) {
		return modelcatalog.Model{}, nil
	}
	v, e := s.ai.store.Overrides(p.ID, name)
	if e != nil {
		return modelcatalog.Model{}, e
	}
	return s.effectiveLimits(p, name, v)
}
func (s *State) effectiveLimits(p store.Provider, name string, v modelcatalog.Overrides) (modelcatalog.Model, error) {
	m := modelcatalog.Resolve(s.ai.catalog.data, s.ai.catalog.data.Provider(p.BaseURL, p.ID), name, v)
	if m.Limit.Context > 0 && (m.Limit.Input > m.Limit.Context || m.Limit.Output > m.Limit.Context) {
		return m, errors.New("invalid context limit")
	}
	return m, nil
}

func valuesOf(v modelcatalog.Overrides) (a [7]string) {
	for i, n := range []int{v.Limit.Context, v.Limit.Input, v.Limit.Output} {
		if n > 0 {
			a[i] = strconv.Itoa(n)
		}
	}
	for i, n := range []*json.Number{v.Cost.Input, v.Cost.Output, v.Cost.Read, v.Cost.Write} {
		if n != nil {
			a[3+i] = n.String()
		}
	}
	return
}
func (s *State) openLimits(p store.Provider, name string) {
	f := &s.ai.cfg.limits
	*f = aiLimitsForm{}
	if s.ai.store == nil {
		return
	}
	v, e := s.ai.store.Overrides(p.ID, name)
	if e != nil {
		f.invalid = true
		return
	}
	f.mapping = v.Mapping
	for i, val := range valuesOf(v) {
		f.values[i].Insert(val)
	}
}
func (f *aiLimitsForm) parse() (v modelcatalog.Overrides, ok bool) {
	for i, d := range []*int{&v.Limit.Context, &v.Limit.Input, &v.Limit.Output} {
		raw := strings.TrimSpace(f.values[i].String())
		if raw == "" {
			continue
		}
		n, e := strconv.Atoi(raw)
		if e != nil || n <= 0 || n > 1<<30 {
			return v, false
		}
		*d = n
	}
	for i, d := range []**json.Number{&v.Cost.Input, &v.Cost.Output, &v.Cost.Read, &v.Cost.Write} {
		raw := strings.TrimSpace(f.values[3+i].String())
		if raw == "" {
			continue
		}
		n := json.Number(raw)
		x, e := n.Float64()
		if e != nil || x < 0 || !json.Valid([]byte(raw)) {
			return v, false
		}
		*d = &n
	}
	v.Mapping = f.mapping
	return v, true
}

// Keep inherited values separate from the editors so that saving a form
// never pins today's catalog values as overrides.
func (f *aiLimitsForm) catalogHints(c modelcatalog.Catalog, p store.Provider, name string) [7]string {
	provider := c.Provider(p.BaseURL, p.ID)
	auto := modelcatalog.Resolve(c, provider, name, modelcatalog.Overrides{Mapping: f.mapping})
	return valuesOf(modelcatalog.Overrides{Model: auto})
}

func (s *State) declareLimits() {
	cfg := &s.ai.cfg
	f := &cfg.limits
	c := &s.ai.catalog
	labels := strings.Split(s.messages.AISettings.ContextLabels, "|")
	p, _ := s.aiProviderByID(cfg.reasoningProviderID)
	hints := f.catalogHints(c.data, p, cfg.reasoningModelName)
	ui.Column().FillWidth().Gap(10).Children(func() {
		indices := []int{0, 1, 2}
		if f.tab == 2 {
			indices = []int{3, 4, 5, 6}
		}
		for _, i := range indices {
			ui.Row().FillWidth().Gap(6).Items(ui.Center).Children(func() {
				ui.Text(labels[i]).Width(148).Color(s.pal.muted)
				field := &f.fields[i]
				field.Bind(&f.values[i])
				hint := hints[i]
				if hint == "" {
					hint = s.messages.AISettings.ContextMissing
					if c.busy {
						hint = "…"
					}
				}
				ui.TextField(field, labels[i], hint, ui.WithID(hitAIModelLimit.At(i))).FillWidth().Height(30)
				ui.Row().Width(28).Shrink(0).Items(ui.Center).Children(func() {
					if f.values[i].RuneCount() == 0 {
						return
					}
					if ui.Button(s.messages.AISettings.ContextReset+" · "+labels[i]).Icon(lucideIcons[iconRefresh]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(s.messages.AISettings.ContextReset).Clicked() {
						f.values[i] = text.Editor{}
					}
				})
			})
		}
	})
}
