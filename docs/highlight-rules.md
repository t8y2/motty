# Sharing keyword highlight rules

Open **Settings → Terminal → Keyword highlighting → Manage rules** and choose
**Export custom rules**. The JSON file contains your custom rules in their
priority order, including their names, colors, match options and disabled
state. Built-in presets stay with Motty and are not exported.

Choose **Import rules** to add rules from a `.json` or `.txt` file. An existing
rule with the same pattern, regex option and case option is kept rather than
replaced, even if the imported name or color differs. Invalid entries and rules
beyond the custom-rule limit are skipped; the result reports both counts.

## Named rules in JSON

A `.json` file is an array of rules:

```json
[
  {
    "name": "Errors",
    "pattern": "ERROR|FAIL",
    "color": "#ff5555",
    "regex": true,
    "case_sensitive": true
  },
  {
    "name": "Maintenance",
    "pattern": "maintenance",
    "color": "yellow",
    "off": true
  }
]
```

Only `pattern` and `color` are required. `name` defaults to the pattern, and
`regex`, `case_sensitive` and `off` default to false. Colors are `red`, `yellow`,
`green`, `cyan`, `blue`, `magenta`, or `#rgb` / `#rrggbb`. JSON escaping preserves
pipes, quotes, backslashes and line breaks in a pattern. Names are normalized
to the same single-line length limit as names entered in the editor.

## Existing text files

The original `.txt` format still works:

```text
ERROR | red
WARN | yellow | case
ERROR|FAIL | #ff5555 | regex case
```

The color and optional flags are read from the right, so regular-expression
alternation remains part of the pattern. Blank lines and lines beginning with
`#` are ignored. Text rules have no separate name; use JSON to supply one.
