package remotetools

// psTextLocale keeps ps numeric fields parseable and asks ps for UTF-8 command
// text. A non-interactive SSH command often starts in the C locale, and macOS
// ps then rewrites each non-ASCII argv byte as an M- sequence, so a Chinese
// path such as 企业微信.app is shown as M-dM-<…. LC_ALL is cleared because it
// overrides the categories below: LC_NUMERIC stays C so CPU and memory keep a
// dot decimal, and LC_CTYPE becomes a UTF-8 locale the host actually has.
// The candidate list matches the archive and shell probes elsewhere in Motty.
// When no UTF-8 locale is installed, LC_CTYPE stays C and the listing still
// parses; hosts whose ps already prints raw argv bytes are unchanged.
const psTextLocale = `LC_ALL=; LC_NUMERIC=C; LC_TIME=C; LC_MESSAGES=C; LC_COLLATE=C; LC_CTYPE=C; ` +
	`if command -v locale >/dev/null 2>&1; then for _motty_ps_locale in C.UTF-8 C.utf8 en_US.UTF-8 en_US.utf8; do ` +
	`case "$(LC_ALL="$_motty_ps_locale" locale charmap 2>/dev/null)" in UTF-8|UTF8) LC_CTYPE=$_motty_ps_locale; break;; esac; done; fi; ` +
	`export LC_ALL LC_NUMERIC LC_TIME LC_MESSAGES LC_COLLATE LC_CTYPE; `
