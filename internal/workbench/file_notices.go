package workbench

import (
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

var fileNoticeHits = tree.Feature("file-notices")
var hitFileNotices = tree.Sub(fileNoticeHits, tree.Name("dismiss"))
var hitFileNoticeAction = tree.Sub(fileNoticeHits, tree.Name("action"))

const maxFileNoticeDetailRunes = 240

type fileNotice struct {
	id            gfx.ID
	title, detail string
	label         *string // Catalog-backed notices follow a language change while visible.
	kind          components.ToastType
	// action is the button beside the text, when the notice offers one.
	action      gfx.ID
	actionLabel string
	onAction    func()
}
type fileNotices struct {
	// A queue painted alongside the main window's notices needs its own hit
	// identities for clicks, hover and focus. A zero mount uses the window's IDs.
	mount gfx.Scope
	queue components.ToastQueue
	items []fileNotice
	next  int
}

func (notices *fileNotices) nextID() gfx.ID {
	notices.next++
	return tree.MountID(notices.mount, hitFileNotices.At(notices.next))
}

func (notices *fileNotices) show(title, detail string, kind components.ToastType) {
	if utf8.RuneCountInString(detail) > maxFileNoticeDetailRunes {
		detail = string([]rune(detail)[:maxFileNoticeDetailRunes]) + "…"
	}
	notices.enqueue(title, detail, nil, kind)
}

func (notices *fileNotices) showLabel(title string, label *string, kind components.ToastType) {
	notices.enqueue(title, "", label, kind)
}

func (notices *fileNotices) enqueue(title, detail string, label *string, kind components.ToastType) {
	now := time.Now()
	for _, item := range notices.items {
		if item.title == title && item.detail == detail && item.label == label {
			notices.queue.Remove(item.id)
			notices.queue.Add(item.id, now, false)
			return
		}
	}
	id := notices.nextID()
	if evicted, ok := notices.queue.Add(id, now, false); ok {
		notices.removeItem(evicted)
		notices.items = append(notices.items, fileNotice{id: id, title: title, detail: detail, label: label, kind: kind})
	}
}

// update replaces a live notice with the latest progress for the same title.
// Reusing its queue ID keeps one auto-expiring toast instead of stacking one
// toast per streamed output line.
func (notices *fileNotices) update(title, detail string, kind components.ToastType) {
	if utf8.RuneCountInString(detail) > maxFileNoticeDetailRunes {
		detail = string([]rune(detail)[:maxFileNoticeDetailRunes]) + "…"
	}
	for index := len(notices.items) - 1; index >= 0; index-- {
		if notices.items[index].title != title {
			continue
		}
		item := &notices.items[index]
		item.detail, item.kind, item.label = detail, kind, nil
		notices.queue.Remove(item.id)
		if evicted, ok := notices.queue.Add(item.id, time.Now(), false); ok {
			notices.removeItem(evicted)
		}
		return
	}
	notices.show(title, detail, kind)
}

// showAction queues a notice with an action button. It is how news that needs
// no immediate answer is announced without a dialog taking the keyboard from
// what the user is doing; whatever it announces must also have a lasting place,
// since the notice expires.
func (notices *fileNotices) showAction(notice fileNotice) {
	if notice.onAction == nil {
		for _, item := range notices.items {
			if item.action == notice.action && item.title == notice.title && item.detail == notice.detail {
				return
			}
		}
	}
	notice.id = notices.nextID()
	if notice.onAction != nil {
		notice.action = tree.MountID(notices.mount, hitFileNoticeAction.At(notices.next))
	}
	if evicted, ok := notices.queue.Add(notice.id, time.Now(), false); ok {
		notices.removeItem(evicted)
		notices.items = append(notices.items, notice)
	}
}

// dismissAction removes the notice whose button is action.
func (notices *fileNotices) dismissAction(action gfx.ID) {
	for _, item := range notices.items {
		if item.action == action {
			notices.queue.Remove(item.id)
			notices.removeItem(item.id)
			return
		}
	}
}

// dismissTitle removes every notice carrying title, such as the progress notice
// of a download that has finished or been cancelled.
func (notices *fileNotices) dismissTitle(title string) {
	kept := notices.items[:0]
	for _, item := range notices.items {
		if item.title == title {
			notices.queue.Remove(item.id)
			continue
		}
		kept = append(kept, item)
	}
	notices.items = kept
}

func (notices *fileNotices) showPathReason(title, format, location, reason string, kind components.ToastType) {
	locationBudget := maxFileNoticeDetailRunes - utf8.RuneCountInString(fmt.Sprintf(format, "", reason))
	if locationBudget < 1 {
		locationBudget = 1
		reasonBudget := maxFileNoticeDetailRunes - utf8.RuneCountInString(fmt.Sprintf(format, "…", ""))
		if reasonBudget < 1 {
			reasonBudget = 1
		}
		reason = truncateRunes(reason, reasonBudget)
	}
	notices.show(title, fmt.Sprintf(format, elideMiddleRunes(location, locationBudget), reason), kind)
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	if limit <= 1 {
		return "…"
	}
	return string(runes[:limit-1]) + "…"
}

func elideMiddleRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	if limit <= 1 {
		return "…"
	}
	kept := limit - 1
	left := (kept + 1) / 2
	right := kept / 2
	return string(runes[:left]) + "…" + string(runes[len(runes)-right:])
}
func (notices *fileNotices) removeItem(id gfx.ID) {
	for i, item := range notices.items {
		if item.id == id {
			notices.items = append(notices.items[:i], notices.items[i+1:]...)
			return
		}
	}
}
func (notices *fileNotices) click(id gfx.ID) bool {
	local, ok := tree.Local(notices.mount, id)
	if !ok {
		return false
	}
	if local.Scope() == hitFileNoticeAction {
		for _, item := range notices.items {
			if item.action == id {
				notices.dismissAction(id)
				item.onAction()
				break
			}
		}
		return true
	}
	if local.Scope() != hitFileNotices {
		return false
	}
	notices.queue.Remove(id)
	notices.removeItem(id)
	return true
}

// paintAt draws the notices in the corner the notification-position setting
// picks. A window that has no setting keeps the top center Motty has always
// used.
func (notices *fileNotices) paintAt(canvas *gfx.Canvas, theme gfx.Theme, bounds gfx.Rect, position components.ToastPosition) {
	now := time.Now()
	for {
		id, ok := notices.queue.Expire(now)
		if !ok {
			break
		}
		notices.removeItem(id)
	}
	offset := float32(0)
	for _, item := range notices.items {
		detail := item.detail
		if item.label != nil {
			detail = *item.label
		}
		snapshot := components.ToastSnapshot{Title: item.title, Description: detail, Type: item.kind, OffsetY: offset}
		layout := components.PaintToast(canvas, theme, bounds, snapshot, components.ToastOptions{Layer: tooltipLayer + 1, DismissID: item.id, ActionID: item.action, ActionLabel: item.actionLabel, Position: position})
		offset += layout.Bounds.Height + 8
		hovered, focused := canvas.Hovered(), canvas.Focused()
		if hovered == item.id || focused == item.id || !item.action.IsZero() && (hovered == item.action || focused == item.action) {
			notices.queue.Pause(item.id, now)
		} else {
			notices.queue.Resume(item.id, now)
		}
	}
	if deadline, ok := notices.queue.NextDeadline(); ok {
		canvas.RequestFrameIn(max(deadline.Sub(now), time.Millisecond))
	}
}
