package workbench

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"

	"motty/internal/i18n"
)

type expectLabels struct {
	title, hint, review, reply, placeholder      string
	add, addCode, code, remove                   string
	locked, conflict, invalid, noCode            string
	cancelled, timeout, done                     string
	duration, invalidDelay                       string
	prompts, prompt, promptHint, invalidPrompt   string
	menuDelay, codeDelay, menuPrompt, codePrompt string
	freshCode, typingCode, takeOver              string
	unreadable, missing, damaged, clear, retry   string
}

func (state *State) expectText() expectLabels {
	switch state.language {
	case i18n.Russian:
		return expectLabels{
			"Автоввод в меню бастионного хоста", "После задержки Motty ждёт приглашения нужного меню или запроса кода и только затем отправляет ответ.",
			"Подключение или шаги изменились. Проверьте шаги, снова установите флажок и сохраните настройки.",
			"Ввод с Enter после каждого шага", "Пункт меню, ID ресурса или команда",
			"Добавить текст или число", "Добавить TOTP", "Автоматический код TOTP", "Удалить",
			"Автоввод недоступен. Проверьте разрешение или разблокируйте хранилище.", "Нельзя включить одновременно автоввод в меню бастионного хоста и команду после входа.", "Введите пункт меню, ID ресурса или команду меню.", "Укажите секрет TOTP в поле «Секретный ключ для одноразовых кодов» выше.",
			"Автоввод в меню бастионного хоста остановлен", "Время ожидания на шаге %d истекло. Автоввод остановлен.", "Данные отправлены в меню бастионного хоста",
			"Мин. задержка (мс)", "Введите целое число от 1 до 60000 мс.",
			"Свои приглашения", "Ждать строку", "Введите приглашение целиком или оставьте поле пустым для автоопределения", "Введите приглашение в одну строку, не более 1000 символов.",
			"Проверка меню через %d с", "Проверка запроса кода через %d с", "Ожидание меню", "Ожидание запроса кода", "Новый код через %d с", "Ввод кода", "Вводить вручную",
			"Не удалось прочитать шаги. Разблокируйте хранилище и повторите попытку.", "Сохранённые шаги не найдены.", "Сохранённые шаги некорректны.", "Удалить шаги", "Повторить",
		}
	case i18n.Chinese:
		return expectLabels{
			"自动操作堡垒机菜单", "每步至少等待指定时间，识别到对应的菜单或验证码提示后再发送。",
			"连接信息或步骤已变更，自动操作已暂停。请核对步骤，勾选后保存以重新启用。",
			"自动输入的内容（每步回车）", "菜单选项、资产编号或菜单命令",
			"添加编号或文本", "添加验证码步骤", "动态验证码（用 OTP 密钥生成）", "移除",
			"堡垒机自动输入未获授权或保险库已锁定，请检查配置", "「自动操作堡垒机菜单」与「登录后命令」不能同时启用", "请填写要输入的菜单选项、资产编号或菜单命令。", "请先在上方「动态验证码（OTP）」中填写 TOTP 密钥",
			"已停止堡垒机自动输入", "第 %d 步超时，已停止自动输入", "堡垒机输入已发送",
			"最短等待（毫秒）", "延迟请填 1 到 60000 之间的整数，单位为毫秒。",
			"自定义提示词", "等待提示词", "留空自动识别，填写后匹配完整提示行", "等待提示词须为单行文本，最多 1000 个字符。",
			"%d 秒后检查菜单", "%d 秒后检查验证码提示", "等待菜单提示", "等待验证码提示", "%d 秒后生成新验证码", "正在输入验证码", "手动接管",
			"无法读取堡垒机步骤，请解锁保险库后重试。", "未找到已保存的堡垒机步骤。", "保存的堡垒机步骤已损坏。", "清除步骤", "重试",
		}
	case i18n.TraditionalChinese:
		return expectLabels{
			"自動操作堡壘機選單", "每一步至少等待指定時間，辨識到對應的選單或驗證碼提示後再傳送。",
			"連線資訊或步驟已變更，自動操作已暫停。請核對步驟，勾選後儲存以重新啟用。",
			"自動輸入的內容（每步按 Enter）", "選單選項、資產編號或選單指令",
			"新增編號或文字", "新增驗證碼步驟", "動態驗證碼（用 OTP 金鑰產生）", "移除",
			"堡壘機自動輸入未授權或保險庫已鎖定", "「自動操作堡壘機選單」與「登入後命令」不能同時啟用", "請填寫要輸入的選單選項、資產編號或選單指令。", "請先在上方的動態驗證碼設定中填寫 TOTP 金鑰",
			"已停止堡壘機自動輸入", "第 %d 步逾時，已停止自動輸入", "堡壘機輸入已傳送",
			"最短等待（毫秒）", "延遲請填 1 到 60000 之間的整數，單位為毫秒。",
			"自訂提示詞", "等待提示詞", "留空自動辨識，填寫後比對完整提示行", "等待提示詞須為單行文字，最多 1000 個字元。",
			"%d 秒後檢查選單", "%d 秒後檢查驗證碼提示", "等待選單提示", "等待驗證碼提示", "%d 秒後產生新驗證碼", "正在輸入驗證碼", "手動接管",
			"無法讀取堡壘機步驟，請解鎖保險庫後重試。", "找不到已儲存的堡壘機步驟。", "儲存的堡壘機步驟已損壞。", "清除步驟", "重試",
		}
	default:
		return expectLabels{
			"Automate bastion host menus", "After each delay, Motty waits for the matching menu or code prompt before sending input.",
			"Connection or steps changed. Review the steps, check the box and save to resume.",
			"Input (Enter after each step)", "Menu choice, asset ID or menu command",
			"Add text or number", "Add TOTP step", "Auto-generated TOTP code", "Remove",
			"Bastion menu automation unavailable. Check approval or unlock the vault.", "Bastion menu automation and a post-login command cannot both be enabled.", "Enter a menu choice, asset ID or menu command.", "Enter a TOTP secret under One-time code (OTP) above.",
			"Stopped bastion menu automation", "Step %d timed out. Automatic input stopped.", "Bastion menu inputs sent",
			"Minimum delay (ms)", "Enter a delay between 1 and 60000 milliseconds.",
			"Custom prompts", "Wait for", "Enter the full prompt or leave blank for automatic detection", "Enter a single-line prompt of up to 1000 characters.",
			"Checking for menu in %ds", "Checking for code prompt in %ds", "Waiting for menu", "Waiting for code prompt", "Next code in %ds", "Entering code", "Take over",
			"Can't read bastion steps. Unlock the vault and retry.", "Saved bastion steps not found.", "Saved bastion steps are invalid.", "Clear steps", "Retry",
		}
	}
}

var (
	expectHits       = tree.Feature("login-expect")
	hitExpectEnable  = tree.ID(expectHits, "enable")
	hitExpectClear   = tree.ID(expectHits, "clear")
	hitExpectRetry   = tree.ID(expectHits, "retry")
	hitExpectAdd     = tree.ID(expectHits, "add")
	hitExpectPrompts = tree.ID(expectHits, "prompts")
	hitExpectPrompt  = tree.Sub(expectHits, tree.Name("prompt"))
	hitExpectField   = tree.Sub(expectHits, tree.Name("field"))
	hitExpectCode    = tree.ID(expectHits, "add-code")
	hitExpectUp      = tree.Sub(expectHits, tree.Name("up"))
	hitExpectDown    = tree.Sub(expectHits, tree.Name("down"))
	hitExpectRemove  = tree.Sub(expectHits, tree.Name("remove"))
	hitExpectCancel  = tree.Sub(expectHits, tree.Name("cancel"))
)

const defaultStepDelay = 1000

type expectRow struct {
	code                 bool
	reply, delay, prompt dialogField
}

func (r *expectRow) delayMS() int {
	ms, err := strconv.Atoi(strings.TrimSpace(r.delay.input.Text()))
	if err != nil || !validStepDelay(ms) {
		return 0
	}
	return ms
}

type expectIssue uint8

const (
	expectInaccessible expectIssue = iota + 1
	expectMissing
	expectDamaged
)

type expectDraft struct {
	enabled, review, showPrompts bool
	editDraft                    bool // correcting a disabled plan must not enable it
	focusField                   gfx.ID
	issue                        expectIssue
	loadedKey                    string
	rows                         []*expectRow
}

func (d *expectDraft) expanded() bool {
	return d.enabled || (d.review || d.editDraft) && len(d.rows) > 0
}

func (d *expectDraft) add(step expectStep) {
	r := &expectRow{code: step.TOTP}
	r.reply.input.SetText(step.Reply)
	r.prompt.input.SetText(step.Prompt)
	d.showPrompts = d.showPrompts || step.Prompt != ""
	r.delay.input.SetText(strconv.Itoa(step.DelayMS))
	d.rows = append(d.rows, r)
}

func (d *expectDraft) plan() expectPlan {
	var p expectPlan
	for _, r := range d.rows {
		p.Steps = append(p.Steps, expectStep{
			Reply: r.reply.input.Text(), TOTP: r.code, DelayMS: r.delayMS(),
			Prompt: strings.TrimSpace(r.prompt.input.Text()),
		})
	}
	return p
}

func (state *State) loadExpect(host Host) {
	d := &state.editor.expect
	key := host.loginSteps.key()
	if key == "" {
		return
	}
	// Unlike autofill, the editor must distinguish a missing entry from a
	// read error before offering to clear it.
	v := state.secrets.vault
	d.issue, d.enabled = expectInaccessible, host.loginSteps.Approval != ""
	if v == nil || v.NeedsConversion() || !v.KeyLoaded() && v.Len() > 0 {
		return
	}
	raw, found, err := v.GetIfKeyLoaded(expectName(host))
	if err != nil {
		return
	}
	d.enabled = false
	if !found {
		d.issue = expectMissing
		return
	}
	p, ok := state.decodeExpect(raw)
	if !ok {
		d.issue = expectDamaged
		return
	}
	// A valid plan can be reviewed even if its approval no longer matches.
	d.issue = 0
	d.loadedKey = state.expectApproval(host, raw)
	d.review = d.loadedKey != key
	d.enabled = !d.review && host.loginSteps.Approval != ""
	for _, step := range p.Steps {
		d.add(step)
	}
}

func (e *hostEditor) stepInput(id gfx.ID) *text.Editor {
	if !e.showExpect() || !e.expect.expanded() {
		return nil
	}
	if i, ok := id.In(hitExpectPrompt); ok && e.expect.showPrompts && i >= 0 && i < len(e.expect.rows) {
		return e.expect.rows[i].prompt.input.GetEditor()
	}
	i, ok := id.In(hitExpectField)
	if !ok || i < 0 || i/2 >= len(e.expect.rows) {
		return nil
	}
	row := e.expect.rows[i/2]
	if i%2 == 1 {
		return row.delay.input.GetEditor()
	}
	if row.code {
		return nil
	}
	return row.reply.input.GetEditor()
}

func (e *hostEditor) showExpect() bool {
	return e.protocol == protocolSSH && !e.bootTerminal()
}

func (d *expectDraft) hasCode() bool {
	return slices.ContainsFunc(d.rows, func(row *expectRow) bool { return row.code })
}

const (
	stepRowHeight    = 40
	stepHeaderHeight = 24
	stepDelayWidth   = 164
	stepHintHeight   = 24
)

func (e *hostEditor) loginStepsHeight() float32 {
	if !e.showExpect() {
		return 0
	}
	const header = dialogCheckHeight + 16
	if e.expect.issue != 0 {
		return header + stepRowHeight
	}
	if !e.expect.expanded() {
		return header
	}
	rows := len(e.expect.rows)
	if e.expect.showPrompts {
		rows *= 2
	}
	return header + stepHintHeight + stepHeaderHeight + float32(rows)*stepRowHeight + 38
}

func (state *State) declareLoginSteps() {
	e := &state.editor
	if !e.showExpect() {
		return
	}
	d := &e.expect
	m := state.expectText()
	if d.issue != 0 && !d.enabled {
		state.declareDialogCheckDisabled(hitExpectEnable, m.title, false, 8, 8)
	} else {
		state.declareDialogCheck(hitExpectEnable, m.title, d.enabled, 8, 8)
	}
	if d.issue != 0 {
		message, action, id := m.unreadable, m.retry, hitExpectRetry
		switch d.issue {
		case expectMissing:
			message, action, id = m.missing, m.clear, hitExpectClear
		case expectDamaged:
			message, action, id = m.damaged, m.clear, hitExpectClear
		}
		ui.Row().FillWidth().Height(stepRowHeight).MarginLeft(24).Gap(8).Items(ui.Center).Children(func() {
			ui.Paragraph(message, 2).Grow(1).LineHeight(18)
			ui.Button(action).Small().Outline().Shrink(0).Hit(id, action)
		})
		return
	}
	if !d.expanded() {
		return
	}
	if d.review && !d.enabled {
		m.hint = m.review
	}
	if !d.focusField.IsZero() {
		ui.Canvas().RequestFocusOnce(d.focusField)
		d.focusField = gfx.ID{}
	}
	ui.Paragraph(m.hint, 2).FontSize(ui.PageTheme().Metrics.FontSizeS).Color(state.pal.muted).
		LineHeight(18).MinHeight(stepHintHeight).MarginLeft(24)
	field := func(f *dialogField, id gfx.ID, label, hint string) ui.Box {
		f.box = ui.TextField(&f.input, label, hint, ui.WithID(id))
		if state.modal == modalNewHost {
			e.form.body.addField(id, f)
		}
		return f.box
	}
	ui.Row().FillWidth().Gap(8).Height(stepHeaderHeight).Items(ui.Center).Children(func() {
		ui.Slot().Width(24)
		ui.Text(m.reply).Grow(1).Color(state.pal.muted).Ellipsis()
		chevron := iconChevronRight
		if d.showPrompts {
			chevron = iconChevronDown
		}
		toggle := ui.Button(m.prompts).XSmall().Ghost().Icon(lucideIcons[chevron]).Shrink(0).Hit(hitExpectPrompts, m.prompts)
		state.noteCheck(hitExpectPrompts, toggle)
		ui.Text(m.duration).Width(stepDelayWidth).Shrink(0).Color(state.pal.muted).Ellipsis()
	})
	for i, r := range d.rows {
		ui.Row().FillWidth().Gap(8).Height(stepRowHeight).Items(ui.Center).Children(func() {
			ui.Text(fmt.Sprintf("%02d", i+1)).Width(24).Color(state.pal.muted)
			if r.code {
				ui.Text(m.code).Weight(gfx.WeightMedium).Ellipsis().Grow(1)
			} else {
				field(&r.reply, hitExpectField.At(i*2), m.reply, m.placeholder).Basis(0).Grow(1)
			}
			move := state.messages.HostGroupActions
			ui.Row().Width(104).Shrink(0).Gap(4).Items(ui.Center).Children(func() {
				action := func(id gfx.ID, label string, icon uint8, visible bool) {
					if !visible {
						ui.Slot().Width(32)
						return
					}
					ui.Button(label).Small().Ghost().Icon(lucideIcons[icon]).IconOnly().Size(32, 28).Hit(id, label).Tooltip(label)
				}
				action(hitExpectUp.At(i), move.MoveUp, iconChevronUp, i > 0)
				action(hitExpectDown.At(i), move.MoveDown, iconChevronDown, i+1 < len(d.rows))
				action(hitExpectRemove.At(i), m.remove, iconTrash, true)
			})
			field(&r.delay, hitExpectField.At(i*2+1), m.duration, strconv.Itoa(defaultStepDelay)).Width(stepDelayWidth).Shrink(0)
		})
		if d.showPrompts {
			ui.Row().FillWidth().Gap(8).Height(stepRowHeight).Items(ui.Center).Children(func() {
				ui.Slot().Width(24)
				ui.Text(m.prompt).Color(state.pal.muted).Shrink(0)
				field(&r.prompt, hitExpectPrompt.At(i), m.prompt, m.promptHint).Basis(0).Grow(1)
			})
		}
	}
	ui.Row().Height(38).FillWidth().Gap(8).Items(ui.Center).Children(func() {
		if len(d.rows) < maxExpectSteps {
			ui.Button(m.add).Icon(lucideIcons[iconPlus]).Small().Outline().Hit(hitExpectAdd, m.add)
			if !d.hasCode() {
				ui.Button(m.addCode).Icon(lucideIcons[iconPlus]).Small().Outline().Hit(hitExpectCode, m.addCode).Tooltip(m.code)
			}
		}
	})
}

func (state *State) clickExpect(id gfx.ID) bool {
	e := &state.editor
	d := &e.expect
	if !e.showExpect() {
		return false
	}
	switch {
	case id == hitExpectClear && (d.issue == expectMissing || d.issue == expectDamaged):
		*d = expectDraft{} // deletion is staged only when the host is saved
	case id == hitExpectRetry && d.issue == expectInaccessible:
		if err := state.loadVaultIdentities(); err != nil {
			state.dialogError = state.vaultErrorText(err)
			return true
		}
		if host, ok := state.hostByID(state.hostDialogID); ok {
			enabled := d.enabled
			*d = expectDraft{}
			state.loadExpect(host)
			d.enabled = d.enabled && enabled
		}
	case d.issue != 0 && (id != hitExpectEnable || !d.enabled):
		return false
	case id == hitExpectEnable:
		d.editDraft = false
		d.enabled = !d.enabled
		if d.enabled && len(d.rows) == 0 {
			d.add(expectStep{DelayMS: defaultStepDelay})
		} else if !d.enabled {
			d.rows = slices.DeleteFunc(d.rows, func(r *expectRow) bool {
				return r.delayMS() == 0 || !r.code && strings.TrimSpace(r.reply.input.Text()) == ""
			})
		}
	case !d.expanded():
		return false
	case id == hitExpectPrompts:
		d.showPrompts = !d.showPrompts
	case id == hitExpectAdd || id == hitExpectCode:
		if len(d.rows) < maxExpectSteps && (id != hitExpectCode || !d.hasCode()) {
			d.add(expectStep{TOTP: id == hitExpectCode, DelayMS: defaultStepDelay})
			if id == hitExpectCode && !e.otpSaved {
				e.otpOpen = true
			}
		}
	default:
		rows := d.rows
		if i, ok := id.In(hitExpectRemove); ok && i >= 0 && i < len(rows) {
			d.rows = slices.Delete(rows, i, i+1)
			d.enabled = d.enabled && len(d.rows) > 0
		} else if i, ok := id.In(hitExpectUp); ok && i > 0 && i < len(rows) {
			rows[i-1], rows[i] = rows[i], rows[i-1]
		} else if i, ok := id.In(hitExpectDown); ok && i >= 0 && i < len(rows)-1 {
			rows[i+1], rows[i] = rows[i], rows[i+1]
		} else {
			return false
		}
	}
	state.dialogError = ""
	return true
}

func (e *expectRun) progressLabel(m expectLabels, remaining time.Duration) string {
	delay, phase := m.menuDelay, m.menuPrompt
	if e.plan.Steps[e.step].TOTP {
		delay, phase = m.codeDelay, m.codePrompt
	}
	if e.typing != nil {
		phase = m.typingCode
	} else if remaining > 0 {
		if e.waitAccount != nil {
			delay = m.freshCode
		}
		phase = fmt.Sprintf(delay, (remaining+time.Second-1)/time.Second)
	}
	return fmt.Sprintf("%d/%d  %s", e.step+1, len(e.plan.Steps), phase)
}

func (state *State) declareExpectProgress(s *Session, width, top float32) {
	t := s.term
	if e := t.expect; e != nil {
		remaining := e.sendAt - state.now()
		m := state.expectText()
		progress := e.progressLabel(m, remaining)
		ui.Row().Absolute().Top(top+6).Right(12).MaxWidth(max(0, width-18)).
			Items(ui.Center).Gap(8).PadSides(2, 2, 2, 8).Background(state.pal.surface).Radius(radius.control).
			Children(func() {
				ui.Text(progress).FontSize(ui.PageTheme().Metrics.FontSizeS).Color(state.pal.text).Ellipsis().EllipsisTooltip(true)
				ui.Button(m.takeOver).XSmall().Secondary().Shrink(0).Hit(hitExpectCancel.At(int(s.ID)), m.takeOver)
			})
		if remaining > 0 {
			ui.Canvas().RequestFrameIn(min(time.Second, remaining))
		}
	} else if t.expectResult != "" {
		if remaining := t.expectResultUntil - state.now(); remaining > 0 {
			ui.Badge(t.expectResult).Secondary().Absolute().Top(top + 6).Right(12).MaxWidth(max(0, width-18))
			ui.Canvas().RequestFrameIn(remaining)
		}
	}
}

func (state *State) clickExpectCancel(id gfx.ID) bool {
	i, ok := id.In(hitExpectCancel)
	if !ok {
		return false
	}
	if s, found := state.sessionByIDPointer(uint32(i)); found && s.term != nil && s.term.expect != nil {
		s.term.stopExpect()
		state.status = state.expectText().cancelled
		state.pendingFocus = state.activeTerminalFocusHit()
	}
	return true
}
