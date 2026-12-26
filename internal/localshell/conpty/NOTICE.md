# Windows local-terminal ConPTY

These are the unmodified Windows binaries from Microsoft's
[`Microsoft.Windows.Console.ConPTY`](https://www.nuget.org/packages/microsoft.windows.console.conpty)
package, version **1.25.261221001**, attached to the
[Windows Terminal v1.25.3551.0 release](https://github.com/microsoft/terminal/releases/tag/v1.25.3551.0),
MIT licensed (see `LICENSE.txt`). Version 1.25.261218001 is skipped: its
`OpenConsole.exe` was miscompiled with unguarded AVX instructions
([microsoft/terminal#21082](https://github.com/microsoft/terminal/issues/21082))
that crash the console host on CPUs without AVX, which drops the shell with it.

Motty's local Windows terminal loads `conpty.dll` instead of the inbox ConPTY in
kernel32. The inbox one re-renders the child's output and consumes its color
queries, so a program's synchronized update (DECSET 2026) is painted after the
end marker and OSC 10/11 never reach the terminal parser. The package's ConPTY
forwards the child's stream instead. Terminal emulators that need the child's
stream unchanged ship the same pair for the same reason.

## Files

| File | Package path | SHA-256 |
| --- | --- | --- |
| `x64/conpty.dll` | `runtimes/win-x64/native/conpty.dll` | `e8df1f6736d612ce87e98f297df525886cd2e084c63957fef9788c514e3b4eed` |
| `x64/x64/OpenConsole.exe` | `build/native/runtimes/x64/OpenConsole.exe` | `2e5cc8d417a065b55815b5ad8e9ade134a7fe6f964025f4ca7a81f32fd67d952` |
| `x64/arm64/OpenConsole.exe` | `build/native/runtimes/arm64/OpenConsole.exe` | `5d0c79e99b372d01a11086c212397517361f4a74568b33389ddbf93239ff5772` |
| `arm64/conpty.dll` | `runtimes/win-arm64/native/conpty.dll` | `a50ce8e75bbb951205494e0a6ed7eb1f6ad3c6455a5e3107c0ed17228901896b` |
| `arm64/arm64/OpenConsole.exe` | `build/native/runtimes/arm64/OpenConsole.exe` | `5d0c79e99b372d01a11086c212397517361f4a74568b33389ddbf93239ff5772` |

The `.nupkg` itself is SHA-256
`96fed34fb8bc8b48eca8b092ca5a11ea39235938ad92827490a108877dcff237`.

`conpty.dll` matches the program's architecture. `OpenConsole.exe` matches the
Windows kernel's architecture, so the x64 tree also carries the arm64 console
host for x64 Motty running on Windows on ARM. The layout follows the package's
MSBuild targets; `conpty.dll` looks for `x64\OpenConsole.exe`,
`arm64\OpenConsole.exe` and `x86\OpenConsole.exe` beside itself.

## Updating

Replace the files and this table together. Verify the package hash and each
file's PE machine type before copying, as the package's MSBuild targets expect;
the release packaging references these paths in `tools/release.sh`. The
installer and portable zip ship the arch tree with the program, and the portable
updater replaces the tree and `motty.exe` as one payload.
