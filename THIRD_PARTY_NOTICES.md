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

## github.com/saintfish/chardet

`internal/filecontent` uses [chardet](https://github.com/saintfish/chardet)
for statistical character encoding detection. Chardet is MIT-licensed and
includes portions derived from ICU. The applicable notices follow.

Copyright (c) 2012 chardet Authors

Permission is hereby granted, free of charge, to any person obtaining a copy of
this software and associated documentation files (the "Software"), to deal in
the Software without restriction, including without limitation the rights to
use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies
of the Software, and to permit persons to whom the Software is furnished to do
so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

ICU License - ICU 1.8.1 and later

COPYRIGHT AND PERMISSION NOTICE

Copyright (c) 1995-2012 International Business Machines Corporation and others

All rights reserved.

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"),
to deal in the Software without restriction, including without limitation
the rights to use, copy, modify, merge, publish, distribute, and/or sell
copies of the Software, and to permit persons
to whom the Software is furnished to do so, provided that the above
copyright notice(s) and this permission notice appear in all copies
of the Software and that both the above copyright notice(s) and this
permission notice appear in supporting documentation.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A
PARTICULAR PURPOSE AND NONINFRINGEMENT OF THIRD PARTY RIGHTS. IN NO EVENT SHALL
THE COPYRIGHT HOLDER OR HOLDERS INCLUDED IN THIS NOTICE BE LIABLE FOR ANY CLAIM,
OR ANY SPECIAL INDIRECT OR CONSEQUENTIAL DAMAGES, OR ANY DAMAGES WHATSOEVER
RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN ACTION OF CONTRACT,
NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF OR IN CONNECTION WITH THE
USE OR PERFORMANCE OF THIS SOFTWARE.

Except as contained in this notice, the name of a copyright holder shall not be
used in advertising or otherwise to promote the sale, use or other dealings in
this Software without prior written authorization of the copyright holder.

## tsshd protocol client and github.com/trzsz/quic-go

`internal/tsshd` implements the client half of the
[trzsz/tsshd](https://github.com/trzsz/tsshd) protocol (v0.1.12), Copyright
(c) 2024-2026 The Trzsz SSH Authors, licensed under the MIT License. The full
license text is in `internal/tsshd/LICENSE` and notes on the client-only
implementation are in `internal/tsshd/NOTICE.md`. It uses
[github.com/trzsz/quic-go](https://github.com/trzsz/quic-go), licensed under the
MIT License.
