# Third-party notices

Motty is distributed under the Apache License 2.0; see `LICENSE`. It includes
the following third-party assets.

## Symbols Nerd Font Mono

`assets/fonts/SymbolsNerdFontMono-Regular.ttf` is part of
[Nerd Fonts](https://github.com/ryanoasis/nerd-fonts) v3.4.0
(NerdFontsSymbolsOnly), Copyright (c) 2014 Ryan L McIntyre, and is licensed
under the MIT License. The full text is in `assets/fonts/LICENSE`.

## SPICE protocol implementation

`internal/spice` is based on
[Shells-com/spice](https://github.com/Shells-com/spice) at commit
`efe943549e7ba1bec3a9a3e5639e82f1b4a24ed9`, Copyright (c) 2021 E Shells Inc.,
licensed under the MIT License. The full text is in `internal/spice/LICENSE`;
the modifications and protocol references are described in
`internal/spice/NOTICE.md`. Protocol constants and message layouts follow the BSD-3-Clause
[spice-protocol](https://gitlab.freedesktop.org/spice/spice-protocol) definitions,
Copyright Red Hat, Inc. `internal/spice/quic/testdata` holds test images from
the upstream project; `test1.png` is the decoded reference for `test1.quic`.

## github.com/pelletier/go-toml/v2

`internal/configformat` uses [go-toml v2](https://github.com/pelletier/go-toml)
for TOML syntax and semantic validation.

The MIT License (MIT)

Copyright (c) 2021 - 2023 Thomas Pelletier

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## X11 color database

`internal/x11/data/rgb.txt` is the X11 color name database (`rgb.txt`) from
[X.Org](https://gitlab.freedesktop.org/xorg), distributed under the MIT/X11
License, Copyright (c) 2005, X.Org Foundation.

## github.com/luo-studio/go-tex

Display LaTeX mathematics is rendered by
[go-tex](https://github.com/luo-studio/go-tex), a Go port of
[RaTeX](https://github.com/erweixin/RaTeX) (KaTeX-compatible math layout),
Copyright (c) 2026 luo-studio and the RaTeX authors, licensed under the MIT
License. Its embedded KaTeX TTFs and the KaTeX font metrics keep their upstream
SIL Open Font License and MIT terms. Rendering uses
[github.com/tdewolff/canvas](https://github.com/tdewolff/canvas) (MIT) and its
transitive dependencies (`star-tex.org/x/tex`, `go-fonts`, `go-text/typesetting`,
`benoitkugler/textlayout`), each under its own license as recorded in the Go
module cache.

## github.com/zkrebbekx/go-mermaid

Mermaid diagrams are rendered by
[go-mermaid](https://github.com/zkrebbekx/go-mermaid), Copyright (c) 2026 Zac
Krebbekx, licensed under the MIT License. Its `raster` package uses
[github.com/srwiley/oksvg](https://github.com/srwiley/oksvg) and
[github.com/srwiley/rasterx](https://github.com/srwiley/rasterx) (BSD 3-Clause
and BSD 2-Clause respectively) and embeds the Arimo font, Copyright 2026 The
Arimo Project Authors, licensed under the SIL Open Font License 1.1 (a copy is
kept at `internal/richtext/mermaid/fonts/OFL.txt`; the embedded font files
there are copied from go-mermaid's raster package).
