package workbench

import (
	"encoding/json"
	"fmt"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"maps"
	"motty/internal/ai/routing"
	"reflect"
	"slices"
	"strconv"
	"time"
)

type routeEditor struct {
	numbers map[int]*routeNumeric
	tab     int
	only    bool
	draft   *routing.Policy
	rule    routeRuleEditor
	clocks  map[int]*routeTimeField
	ranges  map[int]routeRange
}

func routeOrder[T any](a *[]T, i int, del string) func() {
	v := *a
	up := ui.Button("↑").Small().Shrink(0).Disabled(i == 0).Clicked()
	down := ui.Button("↓").Small().Shrink(0).Disabled(i+1 == len(v)).Clicked()
	remove := ui.Button(del).Small().Shrink(0).Clicked()
	return func() {
		switch {
		case remove:
			*a = slices.Delete(v, i, i+1)
		case up && i > 0:
			v[i], v[i-1] = v[i-1], v[i]
		case down && i+1 < len(v):
			v[i], v[i+1] = v[i+1], v[i]
		}
	}
}
func (s *State) routeTargets(list *[]routeModel, groups bool) {
	models := s.routeModels(groups)
	t := s.noteText
	var changes []func()
	for i := range *list {
		ui.Row().Gap(5).Items(ui.Center).Children(func() {
			ui.Text(strconv.Itoa(i + 1)).Shrink(0)
			ui.Select(&(*list)[i], models, s.routeLabel).Basis(0).MinWidth(0).Shrink(1).Grow(1).Changed()
			changes = append(changes, routeOrder(list, i, t("Delete", "删除", "Удалить")))
		})
	}
	for _, f := range changes {
		f()
	}
	if ui.Button(t("+ Add model", "+ 添加模型", "+ Добавить модель")).Small().Disabled(len(models) == 0).Clicked() && len(models) > 0 {
		*list = append(*list, models[0])
	}
}
func (s *State) routeMode(page *settingsPage, mode *routing.Mode, f *routing.Filter, label, desc string) {
	t := s.noteText
	page.group("", func() {
		settingsChoiceRow(page, label, desc, mode, []routing.Mode{routing.Auto, routing.Suggest, routing.Off}, func(m routing.Mode) string {
			switch m {
			case routing.Auto:
				return t("Automatic", "自动", "Автоматически")
			case routing.Suggest:
				return t("Suggest", "建议", "Предлагать")
			}
			return t("Off", "关闭", "Выкл.")
		}, func() {}, nil)
		settingsChoiceRow(page, t("Source models", "生效范围", "Исходные модели"), t("Choose which current models can trigger routing.", "选择哪些当前模型可以触发路由。", "Выберите модели, для которых действует маршрутизация."), &f.Kind, []int{0, 1, 2}, func(i int) string {
			return []string{t("All", "全部模型", "Все"), t("Exclude", "排除指定", "Исключить"), t("Only", "仅限指定", "Только")}[i]
		}, func() {}, nil)
		if f.Kind != 0 {
			routeBlock(func() { s.routeTargets(&f.List, true) })
		}
	})
}
func routeBlock(body func()) { ui.Column().Pad(18).Gap(10).Children(body) }
func routeSwitch(page *settingsPage, value *bool, label, description string, disabled bool) {
	page.lineWith(label, description, aiSwitchWidth, func() { ui.Switch(value, "").Label(label).Disabled(disabled).Shrink(0).Changed() })
}

type routeNumeric struct {
	field ui.Field
	last  int
}

var routeNumbers = tree.Sub(settingsHits, tree.Name("ai-route-number"))

func (ed *routeEditor) stepper(key int, label string, n *int, low, high int) {
	if ed.numbers == nil {
		ed.numbers = make(map[int]*routeNumeric)
	}
	edit := ed.numbers[key]
	if edit == nil {
		edit = &routeNumeric{last: -1}
		edit.field.Alignment = gfx.AlignCenter
		edit.field.Restrict(func(r rune) bool { return r >= '0' && r <= '9' }, len(strconv.Itoa(high)))
		ed.numbers[key] = edit
	}
	id := routeNumbers.At(key)
	focus := ui.Canvas() != nil && ui.Canvas().Focused() == id
	if edit.last != *n || !focus && edit.field.Text() != strconv.Itoa(*n) {
		edit.field.SetText(strconv.Itoa(*n))
	}
	ui.Row().Gap(6).Shrink(0).Items(ui.Center).Children(func() {
		minus := ui.Button("−").Small().Outline().Disabled(*n <= low).Clicked()
		ui.TextField(&edit.field, label, "", ui.WithID(id)).Size(aiStepsValueWidth, 32)
		if v, err := strconv.Atoi(edit.field.Text()); err == nil {
			*n = min(high, max(low, v))
		}
		plus := ui.Button("+").Small().Outline().Disabled(*n >= high).Clicked()
		if minus || plus {
			if plus {
				*n = min(high, *n+1)
			} else {
				*n = max(low, *n-1)
			}
			edit.field.SetText(strconv.Itoa(*n))
		}
		edit.last = *n
	})
}
func (ed *routeEditor) number(page *settingsPage, key int, label, desc string, n *int, high int) {
	page.lineWith(label, desc, aiStepsControlWidth, func() { ed.stepper(key, label, n, 1, high) })
}
func (s *State) routeHelp(v string) {
	ui.Wrap(v).Color(s.pal.muted).FontSize(ui.PageTheme().Metrics.FontSizeS)
}

var hitRouteTabSelect = tree.ID(settingsHits, "ai-route-tab-select")

// The inner tabs of the AI routing settings page.
const (
	routeSettingsFailover = iota
	routeSettingsSchedule
	routeSettingsGeneral
	routeSettingsHistory
)

func (s *State) routeSettingsPolicy() routing.Policy {
	if draft := s.ai.routes.editor.draft; draft != nil {
		return *draft
	}
	return s.ai.routes.Policy
}

// showRouteSettingsTab shows one inner tab of the AI routing page, at its top,
// without changing the saved settings sub-page. Search results use it to place
// a result on an inner tab before the page lays out the anchor.
func (s *State) showRouteSettingsTab(tab int) bool {
	ed := &s.ai.routes.editor
	if ed.tab == tab {
		return false
	}
	ed.tab = tab
	s.settingsScroll = 0
	s.closeSettingsDemo()
	s.settings.pageMotion = gfx.Motion{}
	s.schemeBrowserOpen = false
	return true
}

func (s *State) paintRoutes(page *settingsPage) {
	s.refreshRoutes()
	r := &s.ai.routes
	ed := &r.editor
	t := s.noteText
	if !r.loaded {
		return
	}
	if ed.draft == nil {
		b, _ := json.Marshal(r.Policy)
		ed.numbers = nil
		ed.draft = new(routing.Policy)
		_ = json.Unmarshal(b, ed.draft)
	}
	p := ed.draft
	defer s.applyRouteChanges()
	tabs := []string{t("Failover", "故障转移", "Резервирование"), t("Schedule", "时段路由", "Расписание"), t("General", "通用设置", "Общие"), t("History", "路由日志", "История")}
	ids := []int{routeSettingsFailover, routeSettingsSchedule, routeSettingsGeneral, routeSettingsHistory}
	full := func(i int) string { return tabs[i] }
	label := full
	if !settingsTabStripFits(page, ids, label) {
		short := []string{t("Failover", "转移", "Резерв"), t("Time", "时段", "Время"), t("General", "通用", "Общие"), t("Log", "日志", "Журнал")}
		label = func(i int) string { return short[i] }
	}
	if settingsTabStripFits(page, ids, label) {
		ui.Tabs(&ed.tab, ids, label).Line().Fit().Height(settingsTabStripHeight).Changed()
	} else {
		ui.Select(&ed.tab, ids, full, ui.WithID(hitRouteTabSelect)).Label(t("AI routing", "AI 路由", "Маршрутизация ИИ")).FillWidth().Height(32).MarginSides(2, 0, 2, 0).Changed()
	}
	warning := t("Check tool, image and context support. Switching providers shares context and may incur extra charges.", "请确认模型支持所需工具、图片和上下文长度。跨服务商切换会发送会话上下文，可能增加费用。", "Проверьте поддержку инструментов, изображений и нужного объёма контекста. При смене провайдера вы передаёте ему контекст. Возможны дополнительные расходы.")
	switch ed.tab {
	case routeSettingsFailover:
		s.routeMode(page, &p.Fail, &p.Sources, tabs[0], t("Retry failed requests with a backup model.", "请求失败时，使用备用模型继续当前任务。", "Если запрос не удался, повторить его с резервной моделью."))
		page.group(t("Backup priority", "备用模型优先级", "Приоритет резервных моделей"), func() {

			routeSwitch(page, &p.Advanced, t("Advanced rules", "高级自定义规则", "Расширенные правила"), t("Match HTTP status codes and error messages before using the backup list.", "优先按 HTTP 状态码或错误信息匹配转移目标。", "Перед переходом к резервному списку проверять правила для кодов HTTP и сообщений об ошибках."), false)
			if p.Advanced {
				routeBlock(func() { s.routeRules(p) })
				ui.Divider()
			}
			routeBlock(func() {
				if p.Advanced {
					ui.Text(t("Fallback list", "普通备用列表", "Резервный список")).Bold()
				}
				s.routeTargets(&p.Backup, false)
				s.routeHelp(warning)
			})
		})
		page.group(t("Recovery", "故障恢复", "Восстановление"), func() {
			routeSwitch(page, &p.Cool, t("Cooldown", "启用故障冷却", "Пауза"), t("Temporarily exclude failed targets from automatic routing.", "故障模型暂时不参与自动路由。", "Временно исключать недоступные модели из автоматической маршрутизации."), false)
			if p.Cool {
				ed.number(page, 0, t("Cooldown (min)", "冷却时间（分钟）", "Пауза (мин)"), "", &p.Minutes, 1440)
			}
			routeSwitch(page, &p.Probe, t("Check original model", "检查转移前模型是否恢复", "Проверять исходную модель"), t("Independent probes may cost tokens. Up to five attempts with increasing delays.", "独立探测可能产生少量费用，逐次延长间隔，最多检查五次。", "Отдельные проверки могут расходовать токены. До пяти попыток с растущими интервалами."), false)
			if p.Probe {
				ed.number(page, 1, t("Interval (min)", "探测间隔（分钟）", "Интервал (мин)"), t("First check after cooldown, or after one interval without cooldown. Retry after 1×, 2×, 4× and 8× the interval.", "冷却结束后首次探测，未启用冷却时先等一个间隔。连续失败后依次等待 1、2、4、8 倍间隔，最多探测 5 次。", "Первая проверка пройдёт после паузы, а если пауза отключена, через один интервал. Задержки перед следующими проверками: 1×, 2×, 4× и 8× от интервала."), &p.Interval, 1440)
			} else {
				p.Return = false
			}
			routeSwitch(page, &p.Return, t("Automatically return when idle", "恢复后空闲时自动切回", "Возвращаться при простое"), t("When idle, start a cancellable countdown. When off, locked or rate-limited, ask first.", "探测通过且等待输入时开始倒计时，可取消。关闭、已锁定或达到切换上限时，仅提示手动切回。", "Пока чат ждёт ввода, начнётся обратный отсчёт. Его можно отменить. Если опция отключена, модель закреплена или достигнут лимит, потребуется подтверждение."), !p.Probe)
		})
	case routeSettingsSchedule:
		s.routeMode(page, &p.Schedule, &p.Timed, tabs[1], t("Use the preferred model for each time window.", "在指定时段优先使用对应模型。", "Для каждого интервала использовать выбранную модель."))
		page.group(t("Time windows", "时段优先级", "Интервалы времени"), func() { routeBlock(func() { s.routeSlots(p, page.width); s.routeHelp(warning) }) })
	case routeSettingsGeneral:
		page.group(t("Conversation", "会话策略", "Чат"), func() {
			page.lineWith(t("Session affinity", "保持会话模型（会话亲和性）", "Сохранять модель в чате"), t("Keep using the new model to reduce switches and extra token costs. Other chats are unaffected.", "模型切换后，当前会话将继续使用新模型，减少重复切换和额外的 Token 费用。其他会话不受影响。", "После переключения чат продолжит использовать новую модель. Это сократит число переключений и расход токенов. В других чатах модель не изменится."), 110, func() { ui.Text(t("Always on", "始终启用", "Всегда вкл.")).Color(s.pal.muted) })
			ed.number(page, 2, t("Countdown (s)", "自动切换倒计时（秒）", "Отсчёт (с)"), t("Click the input box to require confirmation.", "点击输入框将取消倒计时，改为手动确认。", "Нажмите в поле ввода, чтобы отменить отсчёт и перейти к ручному подтверждению."), &p.Delay, 600)
			ed.number(page, 3, t("Automatic failovers per task", "单次任务最大自动故障转移次数", "Автопереключений при сбоях на задачу"), "", &p.Max, 100)
			ed.number(page, 4, t("Switches per chat per hour", "每会话每小时最大自动切换次数", "Переключений в час на чат"), t("Further switches require confirmation.", "达到上限后，需手动确认切换。", "Все следующие переключения нужно подтверждать."), &p.Hourly, 1000)
		})
		page.group(tabs[3], func() {
			routeSwitch(page, &p.Log, t("Record events", "记录路由事件", "Записывать события"), t("Record model changes and recovery checks.", "记录模型切换和恢复探测结果。", "Записывать смены модели и результаты проверок доступности."), false)
			ed.number(page, 5, t("Retention (days)", "保留天数", "Срок хранения (дни)"), "", &p.Days, 365)
		})
	case routeSettingsHistory:
		page.group("", func() {
			routeSwitch(page, &ed.only, t("This conversation", "仅当前会话", "Только этот чат"), t("Filter the history and export by conversation.", "仅显示和导出当前会话的记录。", "Показывать и экспортировать историю только для текущего чата."), false)
			routeBlock(func() {
				if ui.Button(t("Export JSON", "导出日志", "Экспорт в JSON")).Clicked() {
					logs := slices.Clone(r.Log)
					if ed.only {
						logs = slices.DeleteFunc(logs, func(l routeLog) bool { return l.Conversation != s.ai.conv })
					}
					data, _ := json.MarshalIndent(logs, "", "  ")
					s.after(func() {
						title := t("Export routing history", "导出路由日志", "Экспорт истории маршрутизации")
						s.saveFileContent(app.SaveFileOptions{Title: title, SuggestedName: "motty-routing.json", DefaultExtension: "json"}, data, func(_ string, err error) {
							if err != nil {
								s.showFileSaveFailure(title, err)
							}
						})
					})
				}
				if ui.Button(t("Clear log", "清空日志", "Очистить журнал")).Clicked() {
					r.Log = slices.DeleteFunc(r.Log, func(l routeLog) bool { return !ed.only || l.Conversation == s.ai.conv })
					s.saveRoutes()
				}
				for i := len(r.Log) - 1; i >= 0; i-- {
					l := r.Log[i]
					if ed.only && l.Conversation != s.ai.conv {
						continue
					}
					ui.Wrap(fmt.Sprintf("%s · %s  %s → %s", l.At.Format("01-02 15:04:05"), s.routeEventLabel(l.Event), s.routeLabel(l.From), s.routeLabel(l.To)))
				}
				if len(r.Log) == 0 {
					s.routeHelp(t("No routing events yet", "暂无路由记录", "Событий маршрутизации пока нет"))
				}
			})
		})
		return
	}
}
func (s *State) applyRouteChanges() bool {
	r := &s.ai.routes
	p := r.editor.draft
	if p == nil || reflect.DeepEqual(*p, r.Policy) {
		return true
	}
	// Stage all policy-dependent changes. A failed write must not cancel
	// a pending decision, invalidate an in-flight probe or discard cooldowns.
	d := r.routeData
	b, err := json.Marshal(p)
	if err != nil {
		return false
	}
	var next routing.Policy
	if json.Unmarshal(b, &next) != nil {
		return false
	}
	if !next.Probe {
		next.Return = false
	}
	d.Policy = next
	if !next.Cool {
		d.Cooling = make(map[string]time.Time)
	}
	d.Sessions = maps.Clone(r.Sessions)
	for id, v := range d.Sessions {
		normalizeRouteSession(next, &v)
		d.Sessions[id] = v
	}
	previous := r.Policy
	session := r.session
	normalizeRouteSession(next, &session)
	if !s.writeRoutes(d, session, false) {
		return false
	}
	normalizeRouteSession(r.Policy, &r.session)
	if !reflect.DeepEqual(next, r.Policy) {
		// adoptRoutes already reconciled prompts and probes with the merged policy.
		return true
	}
	p.Return = next.Return
	if previous.Probe != next.Probe || previous.Fail != next.Fail {
		r.probeGeneration++
	}
	if q := r.pending; q != nil {
		if q.kind == "return" && !next.Probe || q.kind == "time" || q.kind == "fail" && next.Fail == routing.Off {
			s.routeCancel()
		} else {
			s.routePause()
		}
	}
	return true
}
