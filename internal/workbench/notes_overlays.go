package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// declareNoteOverlays declares the menus, popovers and question of one notes
// view: they are page overlays, over the section and over the note window.
func (s *State) declareNoteOverlays(n *notesUI) {
	v := &n.view
	if v.menu == "outline" {
		s.declareNoteOutline(n)
	} else if v.menu != "" {
		s.declareNoteMenu(n)
	}
	if v.menu != "outline" {
		v.outline = noteOutline{}
	}
	if v.popup == "tags" {
		s.declareNoteTagPopup(n)
	} else if v.popup == "hosts" {
		s.declareNoteHostPopup(n)
	}
	if n.confirm != "" {
		s.declareNoteConfirm(n)
	}
	s.declareNoteEditMenu(n)
}

// declareNoteMenu declares the open tree or note menu under its trigger.
func (s *State) declareNoteMenu(n *notesUI) {
	v := &n.view
	var rows menuRows
	add := func(id gfx.ID, label string) { rows.add(components.ContextMenuItem{ID: id, Label: label}) }
	switch v.menu {
	case "tree":
		add(hitNoteSearchToggle, s.noteText("Search notes", "搜索笔记", "Поиск заметок"))
		add(hitNoteAdd, s.noteText("New note", "新建笔记", "Новая заметка"))
		add(hitNoteFolderAdd, s.noteText("New folder", "新建文件夹", "Новая папка"))
		add(hitNoteImport, s.noteText("Import Markdown", "导入 Markdown", "Импорт Markdown"))
		if !browserPlatform() {
			// A page has no local file to keep a note linked to.
			add(hitNoteLinkFile, s.noteText("Link Markdown file", "链接 Markdown 文件", "Связать с файлом Markdown"))
			add(hitNoteLinkFolder, s.noteText("Link Markdown folder", "链接 Markdown 文件夹", "Связать с папкой Markdown"))
		}
		add(hitNoteExportAll, s.noteText("Export ZIP", "导出 ZIP", "Экспорт в ZIP"))
		rows.add(components.ContextMenuItem{ID: hitNoteExpandAll, Label: s.noteExpandLabel(), Disabled: len(n.folders) == 0})
	case "folder":
		if n.page.kind != noteSurfaceSidebar {
			add(hitNoteAdd, s.noteText("New note", "新建笔记", "Новая заметка"))
			add(hitNoteFolderAdd, s.noteText("New folder", "新建文件夹", "Новая папка"))
		}
		add(hitNoteRename, s.noteText("Rename", "重命名", "Переименовать"))
		if n.page.kind != noteSurfaceSidebar {
			add(hitNoteImport, s.noteText("Import Markdown", "导入 Markdown", "Импорт Markdown"))
			if !browserPlatform() {
				// A page has no local file to keep a note linked to.
				add(hitNoteLinkFile, s.noteText("Link Markdown file", "链接 Markdown 文件", "Связать с файлом Markdown"))
				add(hitNoteLinkFolder, s.noteText("Link Markdown folder", "链接 Markdown 文件夹", "Связать с папкой Markdown"))
			}
		}
		if s.noteFolderRoot2(v.menuID) != "" {
			add(hitNoteFolderUnlink, s.noteText("Unlink folder (keep as notes)", "取消文件夹链接（保留为笔记）", "Отвязать папку и оставить заметки"))
		}
		add(hitNoteFolderRemove, s.noteText("Delete folder", "删除文件夹", "Удалить папку"))
	default:
		if count := s.noteSelectedCount(n); count > 1 {
			add(hitNoteDelete, fmt.Sprintf(s.noteText("Delete %d notes", "删除 %d 篇笔记", "Удалить заметки: %d"), count))
			break
		}
		if s.activeSection == sectionTerminal && !s.sidePanelDetached(sidePanelNotes) {
			add(hitNotes, s.noteText("Open library", "打开笔记库", "Открыть библиотеку"))
		}
		add(hitNoteRename, s.noteText("Rename", "重命名", "Переименовать"))
		add(hitNotePin, s.noteText("Pin / unpin", "置顶 / 取消", "Закрепить или открепить"))
		add(hitNoteExport, s.noteText("Export Markdown", "导出 Markdown", "Экспорт в Markdown"))
		if s.noteLinkPath(v.menuID) != "" {
			add(hitNoteLinkUnlink, s.noteText("Unlink file (keep as note)", "取消文件链接（保留为笔记）", "Отвязать файл и оставить заметку"))
		}
		add(hitNoteDelete, s.noteText("Delete note", "删除笔记", "Удалить заметку"))
	}
	if rows.count == 0 {
		v.menu = ""
		return
	}
	anchor, ok := n.page.anchorBox(n)
	if !ok {
		v.menu = ""
		return
	}
	open := true
	ui.Menu(anchor, &open, func(menu *ui.MenuItems) {
		menu.WidthRange(210, 210)
		rows.declare(s.after, menu, func(id gfx.ID) { s.click(id, true) })
	})
	if !open {
		v.menu = ""
	}
}

// declareNoteConfirm declares the question before a note or folder is deleted.
func (s *State) declareNoteConfirm(n *notesUI) {
	description := s.noteText("Delete this note?", "确认删除这篇笔记？", "Удалить эту заметку?")
	if n.confirm == "folder" {
		description = s.noteText("Contents move to the parent folder unless you choose Delete all contents.", "默认将内容移至上一级；也可选择删除全部内容。", "Содержимое переместится в родительскую папку, если не выбрать «Удалить всё содержимое».")
	} else if count := s.noteSelectedCount(n); count > 1 {
		description = fmt.Sprintf(s.noteText("Delete these %d notes?", "确认删除这 %d 篇笔记？", "Удалить выбранные заметки? Выбрано: %d."), count)
	}
	if s.noteConfirmTouchesFiles(n) {
		description += s.noteText(" Files on disk are not deleted.", "磁盘上的文件不会被删除。", " Файлы на диске останутся.")
	}
	open := true
	_ = open
	dialog := ui.Dialog(ui.DialogSpec{
		Title: s.noteText("Confirm deletion", "确认删除", "Подтвердите удаление"), Description: description, Width: 440, Layer: dialogLayer,
		Scope: hitNoteConfirm, DismissID: hitNoteCancel, CloseID: hitNoteCancel, InitialFocusID: hitNoteCancel,
	})
	dialog.Footer(func() {
		s.dialogActionFooter(components.ButtonAction{ID: hitNoteCancel, Label: s.noteText("Cancel", "取消", "Отмена"), Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitNoteConfirm, Label: s.noteText("Confirm", "确认", "Удалить"), Variant: components.ButtonDanger},
		)
		if n.confirm == "folder" {
			label := s.noteText("Delete all contents", "删除全部内容", "Удалить всё содержимое")
			dialogButton(label, components.ButtonDanger, false).Hit(hitNoteDeleteAll, label)
		}
	})
}
