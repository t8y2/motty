package workbench

import (
	"fmt"
	"strconv"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/ai/routing"
)

type routeTimeField struct {
	field ui.Field
	last  int
}

var routeTimes = tree.Sub(settingsHits, tree.Name("ai-route-times"))

// Keep the separator outside the two digit fields. Incomplete input never
// replaces the stored time. On losing focus restore two-digit formatting.
func (ed *routeEditor) timePart(index, n, limit int, label string, disabled bool) int {
	if ed.clocks == nil {
		ed.clocks = map[int]*routeTimeField{}
	}
	f := ed.clocks[index]
	if f == nil {
		f = &routeTimeField{last: -1}
		ed.clocks[index] = f
		f.field.Alignment = gfx.AlignCenter
		f.field.Restrict(func(r rune) bool { return r >= '0' && r <= '9' }, 2)
	}
	id := routeTimes.At(index)
	focus := ui.Canvas() != nil && ui.Canvas().Focused() == id
	value := fmt.Sprintf("%02d", n)
	if f.last != n || (!focus || disabled) && f.field.Text() != value {
		f.field.SetText(value)
	}
	if !disabled && f.field.Text() != "" {
		v, e := strconv.Atoi(f.field.Text())
		if e != nil || v < 0 || v > limit {
			f.field.SetText(value)
			f.field.Select(0, 2)
		} else {
			n = v
		}
	}
	ui.TextField(&f.field, label, "00", ui.WithID(id), ui.MaxLength(2)).Size(30, 32).PadX(3).Shrink(0).Disabled(disabled)
	f.last = n
	return n
}
func (s *State) routeClock(index int, label string, value string, disabled bool) string {
	ed := &s.ai.routes.editor
	v, _ := time.Parse("15:04", value)
	h := ed.timePart(index, v.Hour(), 23, label+s.noteText(" hour", "小时", ", часы"), disabled)
	ui.Text(":")
	m := ed.timePart(index+1, v.Minute(), 59, label+s.noteText(" minute", "分钟", ", минуты"), disabled)
	return fmt.Sprintf("%02d:%02d", h, m)
}

// Keep both endpoints editable while the range is temporarily empty.
// Only publish a complete, valid pair to the auto-saving settings page.
type routeRange struct{ start, end string }

func (ed *routeEditor) setRange(i int, slot *routing.Slot, pair routeRange) bool {
	if pair.start == pair.end {
		if ed.ranges == nil {
			ed.ranges = make(map[int]routeRange)
		}
		ed.ranges[i] = pair
		return false
	}
	delete(ed.ranges, i)
	slot.Start, slot.End = pair.start, pair.end
	return true
}
func (s *State) routeEnabled(disabled *bool, label string) {
	enabled := s.pageFlag(!*disabled)
	if ui.Switch(enabled, "").Label(label).Shrink(0).Changed() {
		*disabled = !*enabled
	}
}
func (s *State) routeSlots(p *routing.Policy, width float32) {
	compact := width < 420
	t := s.noteText
	models := s.routeModels(false)
	s.routeHelp(t("Local time · HH:MM. Earlier rows take priority. Overnight windows use the starting day.", "本地时间，按列表顺序匹配。跨午夜时段按起始日计算。", "Местное время, ЧЧ:ММ. Верхние строки имеют приоритет. Если интервал пересекает полночь, учитывается день начала."))
	move, delta := -1, 0
	for i := range p.Slots {
		v := &p.Slots[i]
		ui.Divider()
		valid := true
		clock := func() {
			ed := &s.ai.routes.editor
			pair, ok := ed.ranges[i]
			if !ok || v.Disabled {
				pair = routeRange{v.Start, v.End}
			}
			pair.start = s.routeClock(4*i, t("Start", "开始", "Начало"), pair.start, v.Disabled)
			ui.Text("–")
			pair.end = s.routeClock(4*i+2, t("End", "结束", "Конец"), pair.end, v.Disabled)
			valid = ed.setRange(i, v, pair)
		}
		if compact {
			ui.Row().Gap(3).Items(ui.Center).Children(clock)
		}
		ui.Row().Gap(3).Items(ui.Center).Children(func() {
			if !compact {
				clock()
			}
			ui.Select(&v.Target, models, s.routeLabel).Basis(0).MinWidth(0).Grow(1).Shrink(1).Disabled(v.Disabled).Changed()
			if ui.Button("↑").Small().Outline().Width(30).PadX(3).Disabled(v.Disabled || i == 0).Clicked() {
				move, delta = i, -1
			}
			if ui.Button("↓").Small().Outline().Width(30).PadX(3).Disabled(v.Disabled || i+1 == len(p.Slots)).Clicked() {
				move, delta = i, 1
			}
			s.routeEnabled(&v.Disabled, t("Enable window", "启用时段", "Включить интервал ")+strconv.Itoa(i+1))
		})
		if !valid {
			ui.Text(t("Not saved: start and end must differ.", "起止时间不能相同，修正后自动保存。", "Не сохранено: начало и конец должны различаться.")).Color(s.pal.danger)
		}
		ui.Row().Items(ui.Center).Justify(ui.Between).Gap(6).Children(func() {
			ui.Row().Basis(0).Grow(1).MaxWidth(268).Pad(2).Gap(2).Background(s.pal.surfaceSoft).Radius(6).Children(func() {
				for j, d := range [...]string{t("M", "一", "Пн"), t("T", "二", "Вт"), t("W", "三", "Ср"), t("T", "四", "Чт"), t("F", "五", "Пт"), t("S", "六", "Сб"), t("S", "日", "Вс")} {
					k := (j + 1) % 7
					fill, ink := s.pal.surfaceSoft, s.pal.muted
					if v.Days[k] {
						fill, ink = s.pal.surfaceHot, s.pal.text
					}
					ui.ToggleBase(&v.Days[k], d).Basis(0).Grow(1).Height(27).Radius(4).Background(fill).
						Center().Disabled(v.Disabled).
						Hover(ui.Look{}.Background(withAlpha(s.pal.text, 0.06).Over(fill))).
						Focus(ui.Look{}.Ring(1.5, s.pal.focus)).Children(func() {
						ui.Text(d).Color(ink)
					}).Changed()
				}
			})
			if ui.Button(t("Delete", "删除", "Удалить")).Small().DangerOutline().Clicked() {
				move, delta = i, 0
			}
		})
	}
	if move >= 0 {
		if delta == 0 {
			p.Slots = append(p.Slots[:move], p.Slots[move+1:]...)
		} else {
			other := move + delta
			p.Slots[move], p.Slots[other] = p.Slots[other], p.Slots[move]
		}
		s.ai.routes.editor.clocks = nil
		ed := &s.ai.routes.editor
		if len(ed.ranges) > 0 {
			shifted := make(map[int]routeRange)
			for i, pair := range ed.ranges {
				switch {
				case delta == 0 && i == move:
					continue
				case delta == 0 && i > move:
					i--
				case i == move:
					i += delta
				case i == move+delta:
					i = move
				}
				shifted[i] = pair
			}
			ed.ranges = shifted
		}
	}
	if ui.Button(t("+ Add window", "+ 添加时段", "+ Добавить интервал")).Small().Disabled(len(models) == 0).Clicked() && len(models) > 0 {
		p.Slots = append(p.Slots, routing.Slot{Target: models[0], Start: "00:00", End: "08:00", Days: [7]bool{true, true, true, true, true, true, true}})
	}
}
