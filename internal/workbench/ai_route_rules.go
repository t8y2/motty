package workbench

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/vivaui/viva/ui"
	"motty/internal/ai/routing"
	"motty/internal/i18n"
)

type routeRuleEditor struct {
	value                                routing.Rule
	index                                int
	testing, custom                      bool
	http, code, message, network, result string
}

func (s *State) predicateLabel(key string) string {
	t := s.noteText
	switch key {
	case "http":
		return t("HTTP status", "HTTP 状态码", "Код ответа HTTP")
	case "code":
		return t("API error code", "API 错误代码", "Код ошибки API")
	case "message":
		return t("Error message", "错误信息", "Текст ошибки")
	case "network":
		return t("Network error", "网络错误", "Ошибка сети")
	case "is":
		return t("Equals", "等于", "Равно")
	case "contains":
		return t("Contains", "包含", "Содержит")
	case "regex":
		return t("Regex", "正则匹配", "Регулярное выражение")
	case "timeout":
		return t("Timeout", "请求超时", "Время ожидания истекло")
	case "reset":
		return t("Reset", "连接重置", "Соединение сброшено")
	case "connect":
		return t("Connection failed", "连接失败", "Не удалось подключиться")
	case "stream":
		return t("Stream error", "流式响应错误", "Ошибка потока")
	case "":
		return t("No network error", "无网络错误", "Нет ошибок сети")
	}
	return key
}

// Route history stores the original event for JSON export. Translate only
// Motty's event codes; rule names and provider details are not labels.
func (s *State) routeEventLabel(event string) string {
	if s.language != i18n.Russian {
		return event
	}
	mode, rest, _ := strings.Cut(event, " ")
	switch mode {
	case "probe":
		success, latency, ok := strings.Cut(rest, " ")
		if ok && strings.HasSuffix(latency, "ms") {
			switch success {
			case "true":
				return "Проверка пройдена · " + strings.TrimSuffix(latency, "ms") + " мс"
			case "false":
				return "Проверка не пройдена · " + strings.TrimSuffix(latency, "ms") + " мс"
			}
		}
	case "auto", "manual":
		prefix := "Автоматически · "
		if mode == "manual" {
			prefix = "Вручную · "
		}
		kind, reason, _ := strings.Cut(rest, " ")
		switch kind {
		case "fail":
			return prefix + "Резервирование · " + s.routeReasonLabel(reason)
		case "time":
			return prefix + "По расписанию · " + reason
		case "return":
			return prefix + "Возврат · " + s.routeReasonLabel(reason)
		}
	}
	return s.routeReasonLabel(event)
}

func (s *State) routeReasonLabel(reason string) string {
	code, _, _ := strings.Cut(reason, " · ")
	switch code {
	case "connect", "stream", "reset", "timeout":
		return s.predicateLabel(code) + reason[len(code):]
	case "Original model check passed", "原模型可用性检测已通过":
		return "Исходная модель снова доступна"
	}
	return reason
}

func (s *State) openRouteRule(i int) {
	ed := &s.ai.routes.editor
	if ed.draft == nil || i >= len(ed.draft.Rules) {
		return
	}
	v := routing.Rule{Conditions: []routing.Condition{{Field: "http", Op: "is"}}}
	if i >= 0 {
		v = ed.draft.Rules[i]
		v.Conditions = v.Predicates()
		v.Targets = slices.Clone(v.Targets)
		v.Status, v.Code, v.Text, v.Network, v.Regex = "", "", "", "", false
	}
	delete(ed.numbers, 6)
	ed.rule = routeRuleEditor{value: v, index: i, custom: v.Minutes > 0}
	s.ai.cfg.dialog = aiDialogRouteRule
}
func (s *State) routeRules(p *routing.Policy) {
	t := s.noteText
	var actions []func()
	for i := range p.Rules {
		v := &p.Rules[i]
		ui.Divider()
		ui.Row().Gap(6).Items(ui.Center).Children(func() {
			name := v.Name
			if name == "" {
				name = t("Unnamed rule", "未命名规则", "Правило без названия")
			}
			title := ui.Text(fmt.Sprintf("%d. %s", i+1, name)).Bold().Ellipsis().Basis(0).Grow(1)
			if v.Disabled {
				title.Strike().Color(s.pal.muted)
			}
			if ui.Button("↑").Small().Outline().Disabled(i == 0).Clicked() {
				actions = append(actions, func() { p.Rules[i-1], p.Rules[i] = p.Rules[i], p.Rules[i-1] })
			}
			if ui.Button("↓").Small().Outline().Disabled(i+1 == len(p.Rules)).Clicked() {
				actions = append(actions, func() { p.Rules[i+1], p.Rules[i] = p.Rules[i], p.Rules[i+1] })
			}
			if ui.Button(t("Edit", "编辑", "Изменить")).Small().Outline().Clicked() {
				ui.After(func() { s.openRouteRule(i) })
			}
			s.routeEnabled(&v.Disabled, t("Enable rule ", "启用规则 ", "Включить правило ")+v.Name)
		})
		source := t("All sources", "全部来源", "Все источники")
		if v.Source.ID != "" {
			source = s.routeLabel(v.Source)
		}
		var conditions, targets []string
		for _, c := range v.Predicates() {
			value := c.Value
			if c.Field == "network" {
				value = s.predicateLabel(value)
			}
			conditions = append(conditions, s.predicateLabel(c.Field)+" "+s.predicateLabel(c.Op)+" "+value)
		}
		for _, m := range v.Targets {
			targets = append(targets, s.routeLabel(m))
		}
		sep := t(" AND ", " 且 ", " И ")
		if v.Any {
			sep = t(" OR ", " 或 ", " ИЛИ ")
		}
		ui.Column().Gap(3).Children(func() {
			ui.Row().Items(ui.Center).Gap(6).Children(func() {
				ui.Text(source).Ellipsis().EllipsisTooltip(true)
				if len(conditions) > 0 {
					ui.Text(strings.Join(conditions, sep)).Color(s.pal.muted).Ellipsis().EllipsisTooltip(true)
				}
				ui.Slot().Grow(1)
				if ui.Button(t("Delete", "删除", "Удалить")).Small().DangerOutline().Clicked() {
					actions = append(actions, func() { p.Rules = slices.Delete(p.Rules, i, i+1) })
				}
			})
			ui.Text("→ " + strings.Join(targets, " → ")).Ellipsis().EllipsisTooltip(true)
		})
	}
	for _, f := range actions {
		f()
	}
	ui.Row().Items(ui.Center).Gap(10).Children(func() {
		if ui.Button(t("+ Add rule", "+ 添加规则", "+ Добавить правило")).Small().Clicked() {
			ui.After(func() { s.openRouteRule(-1) })
		}
		ui.Slot().Grow(1)
		ui.Text(t("Stop if no rule matches", "无匹配规则时停止转移", "Остановиться, если ни одно правило не подошло"))
		ui.Switch(&p.Stop, "").Label(t("Stop if unmatched", "无匹配规则时停止转移", "Остановиться без совпадений")).Changed()
	})
	ui.Divider()
}
func routeFormRow(label string, body func()) {
	ui.Row().Items(ui.Center).Gap(8).Children(func() {
		ui.Text(label).Width(105).Shrink(0)
		body()
	})
}
func (s *State) routeSource(v *routing.Rule) {
	t := s.noteText
	providers := []string{""}
	names := map[string]string{"": t("All providers", "全部服务商", "Все провайдеры")}
	for _, m := range s.routeModels(true) {
		if m.Name == "" {
			p, _ := s.aiProviderByID(m.ID)
			providers = append(providers, m.ID)
			names[m.ID] = p.Name
		}
	}
	routeFormRow(t("Source", "来源", "Источник"), func() {
		if ui.Select(&v.Source.ID, providers, func(id string) string { return names[id] }).Basis(0).Grow(1).Changed() {
			v.Source.Name = ""
		}
		models := []string{""}
		for _, m := range s.routeModels(false) {
			if m.ID == v.Source.ID {
				models = append(models, m.Name)
			}
		}
		ui.Select(&v.Source.Name, models, func(name string) string {
			if name == "" {
				return t("All models", "全部模型", "Все модели")
			}
			return name
		}).Basis(0).Grow(1).Disabled(v.Source.ID == "").Changed()
	})
}
func (s *State) routeConditions(v *routing.Rule) {
	t := s.noteText
	routeFormRow(t("Match", "匹配方式", "Совпадение"), func() {
		ui.Choice(&v.Any, []bool{false, true}, func(any bool) string {
			if any {
				return t("Any condition", "满足任一条件", "Любое условие")
			}
			return t("All conditions", "满足全部条件", "Все условия")
		}).Grow(1).Changed()
	})
	remove := -1
	for i := range v.Conditions {
		c := &v.Conditions[i]
		ui.Row().Gap(6).Items(ui.Center).Children(func() {
			if ui.Select(&c.Field, []string{"http", "message", "code", "network"}, s.predicateLabel).Width(144).Changed() {
				c.Op = "is"
				c.Value = ""
				if c.Field == "message" {
					c.Op = "contains"
				} else if c.Field == "network" {
					c.Value = "timeout"
				}
			}
			ops := []string{"is"}
			if c.Field == "message" || c.Field == "code" {
				ops = append(ops, "contains", "regex")
			}
			ui.Select(&c.Op, ops, s.predicateLabel).Width(110).Disabled(len(ops) == 1).Changed()
			if c.Field == "network" {
				ui.Select(&c.Value, []string{"timeout", "connect", "reset", "stream"}, s.predicateLabel).Grow(1).Changed()
			} else {
				ph := t("Value", "匹配内容", "Значение")
				if c.Field == "http" {
					ph = "429, 500-599"
				}
				ui.TextField(&c.Value, s.predicateLabel(c.Field), ph).Basis(0).Grow(1)
			}
			if ui.Button("×").Small().Label(t("Remove condition", "删除条件", "Удалить условие")).Clicked() {
				remove = i
			}
		})
	}
	if remove >= 0 {
		v.Conditions = slices.Delete(v.Conditions, remove, remove+1)
	}
	ui.Row().Children(func() {
		if ui.Button(t("+ Add condition", "+ 添加条件", "+ Добавить условие")).Small().Outline().Clicked() {
			v.Conditions = append(v.Conditions, routing.Condition{Field: "message", Op: "contains"})
		}
	})
}
func (s *State) routeRuleValid(v routing.Rule) string {
	t := s.noteText
	if strings.TrimSpace(v.Name) == "" {
		return t("Enter a rule name.", "请填写规则名称。", "Введите название правила.")
	}
	if len(v.Conditions) == 0 {
		return t("Add a condition.", "请添加匹配条件。", "Добавьте условие.")
	}
	for i, c := range v.Conditions {
		if !c.Valid() {
			return fmt.Sprintf(t("Invalid condition %d", "请检查第 %d 条匹配条件", "Проверьте условие № %d."), i+1)
		}
	}
	if len(v.Targets) == 0 {
		return t("Add a target model.", "请添加转移目标。", "Добавьте целевую модель.")
	}
	return ""
}
func (s *State) routeRuleDialog() {
	t := s.noteText
	ed := &s.ai.routes.editor
	d := &ed.rule
	v := &d.value
	title := t("Edit failover rule", "编辑转移规则", "Изменить правило резервирования")
	if d.index < 0 {
		title = t("New failover rule", "添加转移规则", "Новое правило резервирования")
	}
	dialog := ui.Dialog(ui.DialogSpec{Title: title, Width: 680, Height: min(740, dialogViewport().Height-42), Layer: dialogLayer, Scope: dialogScope, CloseID: hitAISetFormClose})
	dialog.Body(func() {
		ui.Scroll().Fill().Scrollbars().Children(func() {
			ui.Column().Gap(10).PadSides(2, 14, 8, 2).Children(func() {
				routeFormRow(t("Name", "规则名称", "Название"), func() {
					ui.TextField(&v.Name, t("Rule name", "规则名称", "Название правила"), t("e.g. Model quota", "例如：模型额度耗尽", "Например, исчерпана квота модели")).Grow(1)
				})
				s.routeSource(v)
				s.routeConditions(v)
				ui.Divider()
				ui.Text(t("Targets in priority order", "转移目标", "Модели в порядке приоритета")).Bold()
				s.routeTargets(&v.Targets, false)
				ui.Divider()
				routeFormRow(t("Cooldown scope", "故障冷却范围", "Исключать на время паузы"), func() {
					ui.Choice(&v.Whole, []bool{false, true}, func(all bool) string {
						if all {
							return t("Provider", "整个服务商", "Весь провайдер")
						}
						return t("Failed model", "仅故障模型", "Только модель")
					}).Grow(1).Changed()
				})
				s.routeHelp(t("Source filters requests. Scope excludes the failed model or its provider from automatic routing during cooldown.", "来源决定哪些请求可触发规则。冷却期间，自动路由会跳过故障模型或其服务商的全部模型。", "Источник определяет, к каким запросам применять правило. На время паузы из автоматической маршрутизации можно исключить одну модель или все модели провайдера."))
				routeFormRow(t("Cooldown", "冷却时间", "Пауза"), func() {
					if ui.Choice(&d.custom, []bool{false, true}, func(custom bool) string {
						if custom {
							return t("Custom (min)", "自定义（分钟）", "Задать в минутах")
						}
						return t("Use global", "使用全局设置", "Общие настройки")
					}).Grow(1).Changed() {
						if d.custom {
							v.Minutes = ed.draft.Minutes
						} else {
							v.Minutes = 0
						}
					}
					if d.custom {
						ed.stepper(6, t("Minutes", "分钟", "Минуты"), &v.Minutes, 1, 1440)
					}
				})
				routeFormRow(t("On exhaustion", "目标全部失败后", "Если все модели недоступны"), func() {
					ui.Choice(&v.Stop, []bool{false, true}, func(stop bool) string {
						if stop {
							return t("Stop failover", "停止转移", "Остановить переключение")
						}
						return t("Use fallback list", "使用普通备用列表", "Перейти к резервному списку")
					}).Grow(1).Changed()
				})
				if d.testing {
					ui.Divider()
					routeFormRow(t("Test error", "模拟错误", "Пробная ошибка"), func() {
						ui.TextField(&d.http, "HTTP", "HTTP").Width(80)
						ui.TextField(&d.code, t("API code", "API 代码", "Код API"), t("API error code", "API 错误代码", "Код ошибки API")).Grow(1)
						ui.Select(&d.network, []string{"", "timeout", "connect", "reset", "stream"}, s.predicateLabel).Width(140)
					})
					routeFormRow(t("Message", "错误信息", "Сообщение"), func() {
						ui.TextField(&d.message, t("Message", "错误信息", "Сообщение"), t("Sample message", "输入模拟错误内容", "Пример сообщения")).Grow(1)
					})
				}
			})
		})
	})
	dialog.Footer(func() {
		if ui.Button(t("Test rule", "测试规则", "Проверить правило")).Secondary().Clicked() {
			d.testing = !d.testing
			d.result = ""
		}
		result := d.result
		if d.testing && result == "" {
			test := *v
			test.Disabled = false
			status, _ := strconv.Atoi(d.http)
			if test.Matches(v.Source, routing.Failure{HTTP: status, Message: d.message, Code: d.code, Network: d.network}) {
				result = t("Matched", "匹配成功", "Есть совпадение")
			} else {
				result = t("No match", "未匹配", "Нет совпадений")
			}
		}
		ui.Text(result).Grow(1).Ellipsis().EllipsisTooltip(true)
		if ui.Button(s.messages.Cancel).Secondary().Clicked() {
			ui.After(s.aiCloseDialog)
		}
		if ui.Button(t("Save", "保存", "Сохранить")).Primary().Clicked() {
			if d.result = s.routeRuleValid(*v); d.result == "" {
				ui.After(s.saveRouteRule)
			}
		}
	})
	if dialog.Dismissed() {
		s.aiCloseDialog()
	}
}

func (s *State) saveRouteRule() {
	r := &s.ai.routes
	ed := &r.editor
	d := &ed.rule
	if s.ai.cfg.dialog != aiDialogRouteRule || ed.draft == nil || d.index >= len(ed.draft.Rules) {
		return
	}
	before := ed.draft.Rules
	rules := slices.Clone(before)
	if d.index < 0 {
		rules = append(rules, d.value)
	} else {
		rules[d.index] = d.value
	}
	ed.draft.Rules = rules
	if !s.applyRouteChanges() {
		ed.draft.Rules = before
		d.result = s.noteText("Could not save rule. Please retry.", "规则保存失败，请重试。", "Не удалось сохранить правило. Повторите попытку.")
		return
	}
	// A competing writer may already have closed the dialog in adoptRoutes.
	if s.ai.cfg.dialog == aiDialogRouteRule {
		s.aiCloseDialog()
	}
	if !reflect.DeepEqual(r.Policy.Rules, rules) {
		s.ai.cfg.notice = s.noteText("Another window changed the rules. Your edit was not saved. Please reopen the rule.", "其他窗口已修改规则，本次修改未保存，请重新打开规则。", "В другом окне изменили правила. Ваши изменения не сохранились. Откройте правило заново.")
	}
}
