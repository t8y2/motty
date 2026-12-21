#!/bin/sh
# Run with a packaged Linux binary, a private Wayland compositor and an X display.
# Mesa lavapipe is sufficient to exercise Vulkan on a machine without a GPU.
set -eu
program=${1:?pass the packaged Motty executable}
: "${DISPLAY:?an X display is required}"
: "${WAYLAND_DISPLAY:?a Wayland display is required}"
test_home=$(mktemp -d)
trap 'rm -rf "$test_home"' EXIT
unset GDK_BACKEND WAYLAND_SOCKET VIVA_HEADLESS VIVA_LINUX_RENDERER VIVA_SOFTWARE_RENDERING
unset XDG_CONFIG_HOME XDG_CACHE_HOME XDG_DATA_HOME XDG_STATE_HOME
export VIVA_PROFILE_STARTUP=1 VIVA_TEST_AUTOCLOSE=1 MOTTY_LANG=zh-CN

check() {
    name=$1
    backend=$2
    renderer=$3
    shift 3
    log="$test_home/$name.log"
    mkdir "$test_home/$name"
    if ! env HOME="$test_home/$name" MOTTY_DATA_DIR="$test_home/$name/data" "$@" \
        timeout -k 2 20 "$program" >"$log" 2>&1; then
        cat "$log" >&2
        exit 1
    fi
    cat "$log"
    test "$(grep -cx "viva_backend=$backend" "$log")" = 1
    grep -Exq "viva_renderer=($renderer)" "$log"
}

check default wayland 'vulkan|cpu' XDG_SESSION_TYPE=wayland
(unset DISPLAY; check native wayland vulkan XDG_SESSION_TYPE=wayland VIVA_LINUX_RENDERER=vulkan)
check software wayland cpu XDG_SESSION_TYPE=wayland VIVA_SOFTWARE_RENDERING=1
check x11 xcb vulkan XDG_SESSION_TYPE=x11 VIVA_LINUX_RENDERER=vulkan
check fallback xcb cpu WAYLAND_DISPLAY="$test_home/missing" XDG_SESSION_TYPE=wayland VIVA_SOFTWARE_RENDERING=1

# A broken Vulkan loader must keep the Wayland shell. A broken GTK loader
# can only fall back before application startup, with X11 available.
mkdir "$test_home/novulkan" "$test_home/nogtk"
: > "$test_home/novulkan/libvulkan.so.1"
: > "$test_home/nogtk/libgtk-3.so.0"
check novk wayland cpu XDG_SESSION_TYPE=wayland VIVA_LINUX_RENDERER=vulkan LD_LIBRARY_PATH="$test_home/novulkan${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
check nofrontend xcb cpu XDG_SESSION_TYPE=wayland VIVA_SOFTWARE_RENDERING=1 LD_LIBRARY_PATH="$test_home/nogtk${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
