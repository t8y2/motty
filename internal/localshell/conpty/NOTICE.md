# Windows local-terminal ConPTY

These are the unmodified Windows binaries from Microsoft's
[`Microsoft.Windows.Console.ConPTY`](https://www.nuget.org/packages/microsoft.windows.console.conpty)
package, version **1.25.261218001**, MIT licensed (see `LICENSE.txt`).

Motty's local Windows terminal loads `conpty.dll` instead of the inbox ConPTY in
kernel32. The inbox one re-renders the child's output and consumes its color
queries, so a program's synchronized update (DECSET 2026) is painted after the
end marker and OSC 10/11 never reach the terminal parser. The package's ConPTY
forwards the child's stream instead. Terminal emulators that need the child's
stream unchanged ship the same pair for the same reason.

## Files

| File | Package path | SHA-256 |
| --- | --- | --- |
| `x64/conpty.dll` | `runtimes/win-x64/native/conpty.dll` | `0942fb3251d93a0da10fdb14a67addd841ed884fa2e3198edebcf11a226d6a12` |
| `x64/x64/OpenConsole.exe` | `build/native/runtimes/x64/OpenConsole.exe` | `df8593637a0609b291633c5652bdf887b3d7375c2e68194f56a6593525744980` |
| `x64/arm64/OpenConsole.exe` | `build/native/runtimes/arm64/OpenConsole.exe` | `21188193fb0927959b3d52dcb0cf9d45a2ed02a86dab88c8bd807dd9a3f39cad` |
| `arm64/conpty.dll` | `runtimes/win-arm64/native/conpty.dll` | `d062c80c15ac6ddf588e87ea0a1c7932b2105d59645c3b7459a24ea8d7236eba` |
| `arm64/arm64/OpenConsole.exe` | `build/native/runtimes/arm64/OpenConsole.exe` | `21188193fb0927959b3d52dcb0cf9d45a2ed02a86dab88c8bd807dd9a3f39cad` |

The `.nupkg` itself is SHA-256
`86e2d70f26646b6d717471d31d3c66651de9c2d96fd3e893a798e1682c9054ed`.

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
