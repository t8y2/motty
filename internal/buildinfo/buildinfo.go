// Package buildinfo names the program variant selected at build time.
package buildinfo

// Version is the release version of this build, the one the updater compares
// against and the one a program learns from TERM_PROGRAM_VERSION.
const Version = "0.4.100"

// TerminalProgram is the name this terminal reports to the programs it runs in
// TERM_PROGRAM. It stays the released name in a development build: a program
// asking which terminal runs it should get the same answer for every Motty
// build, and a "Dev" suffix would name a terminal nothing supports.
const TerminalProgram = "Motty"

// ProductName is the user-visible name of this build.
const ProductName = productName

// DataName separates development data from the installed application's data.
const DataName = dataName

// Development reports whether this binary was built with the dev tag.
const Development = development

// DockBadge is the label the build puts in the red badge macOS draws at the
// corner of the application's Dock icon. A development build marks the running
// copy this way instead of renaming the product inside its own interface; an
// empty label means no badge.
const DockBadge = dockBadge
