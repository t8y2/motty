# Palette-aware Window Contrast Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make detached SFTP and remote-file editing windows visibly distinct while adapting to Motty's existing appearance and terminal-scheme palettes.

**Architecture:** Reuse `palette.windowStroke`, `palette.shell`, and `palette.line`; do not add fixed colors or change Viva. Apply the tokens to detached-window borders, shared title strips, and the file editor's working surface.

**Tech Stack:** Go, Motty workbench UI, Viva `app` and `ui` APIs.

**Spec:** `docs/superpowers/specs/2026-12-05-window-surface-contrast-design.md`

## Global Constraints

- Use the active Motty UI palette, including the palette derived from a followed terminal scheme.
- Keep ANSI accent colors for selected and focused states.
- Do not modify Viva or introduce new fixed color values.
- Do not add or run tests in this task unless requested by the user.

## Review Focus

- Dark and light appearance keep the same visual hierarchy using their existing palette tokens.
- Follow-terminal schemes with very dark or light backgrounds keep the frame visible.
- Changing the active scheme while a detached window is open updates its border.
- Selected and focused controls retain their current accent colors.
- The shared title strip keeps the same total height and platform button insets.

---

### Task 1: Apply palette-aware detached-window chrome

**Files:**
- Modify: `internal/workbench/sftp_window.go`
- Modify: `internal/workbench/file_editor_window.go`
- Modify: `internal/workbench/file_documents.go`
- Modify: `internal/workbench/window_titlebar.go`

**Steps:**

- [x] Set detached SFTP, document, and comparison window borders from the live `windowStroke` token while preserving their clear colors.
- [x] Give the shared custom title strip the `shell` surface and a `line` divider, preserving its current total height and titlebar insets.
- [x] Review the diff to confirm all colors come from the active palette and no selection/focus accent was repurposed.

### Task 2: Outline the remote editor working surface

**Files:**
- Modify: `internal/workbench/file_window_ui.go`

**Steps:**

- [x] Put the editor and comparison working areas inside a neutral one-pixel outline using the active `line` token; keep editor contents and selection rendering unchanged.
- [x] Review the diff to confirm the content bounds still fill the available space and no fixed colors were added.
