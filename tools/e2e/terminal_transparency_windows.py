"""Check desktop transparency on a Windows test desktop with Python and Tk.

Start Motty maximized over a smaller saved window, with an empty local terminal,
no side panels, background image or blur, and partial terminal transparency.
Pass the process's MainWindowHandle (decimal or hex). The test restores and
maximizes that window, then changes the background underneath it.
"""

import ctypes
import sys
import time
import tkinter as tk
from ctypes import wintypes


def check(hwnd):
    user = ctypes.WinDLL("user32", use_last_error=True)
    user.SetProcessDPIAware()
    name = ctypes.create_unicode_buffer(128)
    user.GetClassNameW(hwnd, name, len(name))
    if name.value != "VivaNativeWindow" or not user.IsZoomed(hwnd):
        raise SystemExit("Expected a maximized Motty window")

    user.ShowWindow(hwnd, 9)  # SW_RESTORE
    time.sleep(0.5)
    user.ShowWindow(hwnd, 3)  # SW_MAXIMIZE
    time.sleep(0.5)
    bounds = wintypes.RECT()
    if not user.GetClientRect(hwnd, ctypes.byref(bounds)):
        raise ctypes.WinError(ctypes.get_last_error())
    origin = wintypes.POINT()
    if not user.ClientToScreen(hwnd, ctypes.byref(origin)):
        raise ctypes.WinError(ctypes.get_last_error())

    # Sample the same empty cells over two desktop colors. Opaque remnants
    # of the restored window hide the change in just part of the terminal.
    board = tk.Tk()
    board.overrideredirect(True)
    board.geometry(f"{bounds.right}x{bounds.bottom}")
    board.update()
    handle = user.GetParent(board.winfo_id())
    user.GetDC.restype = wintypes.HDC
    user.ReleaseDC.argtypes = [wintypes.HWND, wintypes.HDC]
    get_pixel = ctypes.WinDLL("gdi32").GetPixel
    get_pixel.argtypes = [wintypes.HDC, ctypes.c_int, ctypes.c_int]

    def sample(color):
        board.configure(bg=color)
        board.update()
        if not user.SetWindowPos(handle, hwnd, origin.x, origin.y, 0, 0, 0x11):
            raise ctypes.WinError(ctypes.get_last_error())
        time.sleep(0.5)
        dc = user.GetDC(0)
        try:
            pixels = {}
            for i in range(1, 5):
                for j in range(1, 5):
                    x, y = bounds.right * i // 5, bounds.bottom * j // 5
                    pixels[x, y] = get_pixel(dc, origin.x + x, origin.y + y)
            return pixels
        finally:
            user.ReleaseDC(0, dc)

    try:
        dark = sample("black")
        light = sample("white")
        if any(dark[p] == 0 and light[p] == 0xffffff for p in dark):
            raise SystemExit("Test background exposed directly, check window placement")
        blocked = [point for point in dark if dark[point] == light[point]]
        if blocked:
            raise SystemExit(f"Desktop not visible at {blocked}")
        print(f"Desktop visible at all {len(dark)} points")
    finally:
        board.destroy()


if __name__ == "__main__":
    check(int(sys.argv[1], 0))
