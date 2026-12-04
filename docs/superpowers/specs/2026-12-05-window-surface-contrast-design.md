# Palette-aware window boundaries

## Intent

Make Motty's detached SFTP window and remote-file editor easier to distinguish from the workbench behind them. Give the window frame, title strip, and working surface clear but restrained boundaries.

## Goals

- Reuse Motty's existing neutral palette tokens for the outer window edge, title strip, and editor surface.
- Preserve the selected terminal scheme's colors and reserve the accent color for selected or focused controls.
- Keep the result readable in dark, light, and follow-terminal appearance modes, including user-provided terminal schemes.

## Non-goals

- Do not add fixed RGB colors or derive window chrome from ANSI accent colors.
- Do not change Viva's shared window or popup defaults.
- Do not draw boxes around individual file rows or change their layout.

## Design

Motty already derives neutral surfaces and borders from the current appearance and, when follow-terminal appearance is enabled, from the selected terminal scheme's background. Use `palette.windowStroke` for detached window edges, `palette.shell` and `palette.line` for the shared title strip, and `palette.line` for the editor working-area outline. Keep existing window clear fills and selection/focus accents intact.

Apply the window edge to detached SFTP and document windows, including comparison windows that share the document chrome. The shared title strip should use the shell surface and a one-pixel divider while keeping its total height unchanged. The editor's working area should have an inset neutral outline; its text, code colors, and focus treatment remain unchanged.

## Constraints

- Resolve colors from the live Motty palette so open windows follow appearance or terminal-scheme changes.
- Keep all changes in Motty; Viva continues to render the color Motty supplies.
