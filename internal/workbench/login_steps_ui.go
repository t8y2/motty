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
	title, add, remove, reply, code, placeholder string
	locked, conflict, invalid, noCode            string
	cancelled, timeout, done, progress, waiting  string
	duration, invalidDelay, countdown            string
}

func (state *State) expectText() expectLabels {
	switch state.language {
	case i18n.Chinese:
		return expectLabels{
			"登录步骤", "添加文本", "移除", "发送内容（自动回车）", "本主机动态验证码", "选项或命令",
			"登录步骤未获授权或保险库已锁定，请重新检查配置", "请先清空高级设置里的登录后命令", "请补全发送文本。", "请先填写本主机的 TOTP 密钥",
			"已停止登录步骤", "第 %d 步超时，已停止自动输入", "登录步骤已发送", "等待 %d/%d　·　手动接管", "等待新验证码 %d 秒　·　手动接管",
			"等待（毫秒）", "延迟请填 1 到 60000 之间的整数，单位为毫秒。", "%d 秒后发送 · 手动接管",
		}
	case i18n.TraditionalChinese:
		return expectLabels{
			"登入步驟", "新增文字", "移除", "傳送內容（自動換行）", "動態驗證碼 (TOTP)", "選項或指令",
			"登入步驟未授權或保險庫已鎖定", "請先清空進階設定中的登入後命令", "請填妥傳送文字。", "請先儲存本主機的 TOTP 金鑰",
			"已停止登入步驟", "第 %d 步逾時，已停止自動輸入", "已傳送登入步驟", "等待 %d/%d　·　手動接管", "等待新驗證碼 %d 秒　·　手動接管",
			"等待（毫秒）", "延遲請填 1 到 60000 之間的整數，單位為毫秒。", "%d 秒後傳送 · 手動接管",
		}
	default:
		return expectLabels{
			"Login steps", "Add text", "Remove", "Send + Enter", "Host TOTP code", "Option or command",
			"Login steps unavailable. Check approval or unlock the vault.", "Clear the post-login command in Advanced settings.", "Fill in the text.", "Save a TOTP secret for this host first.",
			"Stopped login steps", "Step %d timed out. Automatic input stopped.", "Login steps sent", "Waiting %d/%d · Take over", "Next code in %ds · Take over",
			"Delay (ms)", "Enter a delay between 1 and 60000 milliseconds.", "Sending in %ds · Take over",
		}
	}
}

var (
	expectHits      = tree.Feature("login-expect")
	hitExpectEnable = tree.ID(expectHits, "enable")
	hitExpectAdd    = tree.ID(expectHits, "add")
	hitExpectField  = tree.Sub(expectHits, tree.Name("field"))
	hitExpectCode   = tree.ID(expectHits, "add-code")
	hitExpectUp     = tree.Sub(expectHits, tree.Name("up"))
	hitExpectDown   = tree.Sub(expectHits, tree.Name("down"))
	hitExpectRemove = tree.Sub(expectHits, tree.Name("remove"))
	hitExpectCancel = tree.Sub(expectHits, tree.Name("cancel"))
)

const defaultStepDelay = 1000

type expectRow struct {
	code         bool
	reply, delay dialogField
}

func (r *expectRow) delayMS() int {
	ms, err := strconv.Atoi(strings.TrimSpace(r.delay.input.Text()))
	if err != nil || !validStepDelay(ms) {
		return 0
	}
	return ms
}

type expectDraft struct {
	enabled, unavailable bool
	rows                 []*expectRow
}

func (d *expectDraft) add(step expectStep) {
	r := &expectRow{code: step.TOTP}
	r.reply.input.SetText(step.Reply)
	r.delay.input.SetText(strconv.Itoa(step.DelayMS))
	d.rows = append(d.rows, r)
}

func (d *expectDraft) plan() expectPlan {
	var p expectPlan
	for _, r := range d.rows {
		p.Steps = append(p.Steps, expectStep{Reply: r.reply.input.Text(), TOTP: r.code, DelayMS: r.delayMS()})
	}
	return p
}

func (state *State) loadExpect(host Host) {
	d := &state.editor.expect
	key := host.loginSteps.key()
	if key == "" {
		return
	}
	p, ok := state.readExpect(host, key)
	if !ok {
		d.unavailable = true
		return
	}
	d.enabled = host.loginSteps.Approval != ""
	for _, step := range p.Steps {
		d.add(step)
	}
}

func (e *hostEditor) stepInput(id gfx.ID) *text.Editor {
	i, ok := id.In(hitExpectField)
	if !ok || !e.showExpect() || !e.expect.enabled || i < 0 || i/2 >= len(e.expect.rows) {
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
	stepDelayWidth   = 110
)

func (e *hostEditor) loginStepsHeight() float32 {
	if !e.showExpect() {
		return 0
	}
	const header = dialogCheckHeight + 16
	if !e.expect.enabled {
		return header
	}
	return header + stepHeaderHeight + float32(len(e.expect.rows))*stepRowHeight + 38
}

func (state *State) declareLoginSteps() {
	e := &state.editor
	if !e.showExpect() {
		return
	}
	d := &e.expect
	m := state.expectText()
	if d.unavailable {
		ui.Text(m.locked).Height(36).Ellipsis()
		return
	}
	state.declareDialogCheck(hitExpectEnable, m.title, d.enabled, 8, 8)
	if !d.enabled {
		return
	}
	field := func(f *dialogField, id gfx.ID, label, hint string) ui.Box {
		f.box = ui.TextField(&f.input, label, hint, ui.WithID(id))
		if state.modal == modalNewHost {
			e.form.body.addField(id, f)
		}
		return f.box
	}
	ui.Row().FillWidth().Gap(8).Height(stepHeaderHeight).Items(ui.Center).Children(func() {
		ui.Slot().Width(24)
		ui.Text(m.reply).Grow(1).Color(state.pal.muted)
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
	}
	ui.Row().Height(38).FillWidth().Gap(8).Items(ui.Center).Children(func() {
		if len(d.rows) < maxExpectSteps {
			ui.Button("+ "+m.add).Small().Outline().Hit(hitExpectAdd, m.add)
			if !d.hasCode() {
				ui.Button("+ "+m.code).Small().Outline().Hit(hitExpectCode, m.code)
			}
		}
	})
}

func (state *State) clickExpect(id gfx.ID) bool {
	e := &state.editor
	d := &e.expect
	if !e.showExpect() || d.unavailable {
		return false
	}
	switch {
	case id == hitExpectEnable:
		d.enabled = !d.enabled
		if d.enabled && len(d.rows) == 0 {
			d.add(expectStep{DelayMS: defaultStepDelay})
		} else if !d.enabled {
			d.rows = slices.DeleteFunc(d.rows, func(r *expectRow) bool {
				return r.delayMS() == 0 || !r.code && strings.TrimSpace(r.reply.input.Text()) == ""
			})
		}
	case !d.enabled:
		return false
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
			d.enabled = len(d.rows) > 0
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

func (state *State) declareExpectProgress(s *Session, width, top float32) {
	e := s.term.expect
	if e == nil {
		return
	}
	m := state.expectText()
	label := fmt.Sprintf(m.progress, e.step+1, len(e.plan.Steps))
	if remain := e.sendAt - state.now(); remain > 0 {
		format := m.countdown
		if e.waitAccount != nil {
			format = m.waiting
		}
		label = fmt.Sprintf("%d/%d · ", e.step+1, len(e.plan.Steps)) + fmt.Sprintf(format, (remain+time.Second-1)/time.Second)
		ui.Canvas().RequestFrameIn(min(time.Second, remain))
	}
	ui.Button(label).XSmall().Secondary().Hit(hitExpectCancel.At(int(s.ID)), label).Absolute().Top(top + 6).Right(12).MaxWidth(max(0, width-18))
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
