#!/usr/bin/env bash
# Run from the Motty checkout. The CNB mirror can be several hours behind.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
motty=https://github.com/t8y2/motty.git
viva=https://github.com/vivaui/viva.git

fail() { echo "Motty workspace: $*" >&2; exit 1; }
if ! git remote get-url github >/dev/null 2>&1; then
    git remote add github "$motty"
fi
[[ $(git remote get-url github) == "$motty" ]] || fail 'unexpected github remote'
if [[ $(git branch --show-current) == main ]]; then
    git fetch --no-tags github refs/heads/main:refs/remotes/github/main
    if [[ $(git rev-parse HEAD) != $(git rev-parse github/main) ]]; then
        [[ -z $(git status --porcelain) ]] || fail 'main has local work. Use an isolated checkout.'
        git merge-base --is-ancestor HEAD github/main || fail 'local main cannot fast-forward'
        git merge --ff-only github/main
    fi
fi

# go.mod replaces github.com/vivaui/viva with ../viva. Follow the same pin as CI.
pin=$(awk '$1 == "VIVA_REF:" {print $2}' .github/workflows/tests.yml)
[[ $pin =~ ^[0-9a-f]{40}$ ]] || fail 'expected a single pinned VIVA_REF in tests.yml'
if [[ ! -e ../viva && ! -L ../viva ]]; then
    git init -q ../viva
    git -C ../viva remote add origin "$viva"
fi
(
    cd ../viva
    [[ $(git rev-parse --show-toplevel) == "$(pwd -P)" ]] || fail 'expected a sibling Viva repository'
    [[ $(git remote get-url origin) == "$viva" ]] || fail 'unexpected Viva remote'
    [[ -z $(git status --porcelain) ]] || fail 'Viva has local changes. Use an isolated checkout.'
    if [[ $(git rev-parse --verify -q HEAD || true) != "$pin" ]]; then
        if git rev-parse --verify -q HEAD >/dev/null; then
            [[ $(git config --get motty.managedPin || true) == "$(git rev-parse HEAD)" && -z $(git branch --show-current) ]] ||
                fail 'will not switch an existing Viva checkout'
        fi
        git fetch --no-tags --depth=1 origin "$pin"
        git switch --detach "$pin"
        git config motty.managedPin "$pin"
    fi
)
go mod download
printf 'Motty %s, Viva %s, %s\n' "$(git rev-parse HEAD)" "$pin" "$(go version)"
