#!/usr/bin/env python3
# Janela webview flutuante do sfrega: GTK3 + WebKit2 sem decorações,
# sempre acima, posicao/tamanho ditados pelo arquivo de conf
# ("x y w h url" em pixels de tela). Se o conf sumir ou ficar
# ilegivel, a janela se fecha. Escape / Ctrl+W / Ctrl+Q fecham.
import os
import subprocess
import sys

import gi

gi.require_version("Gtk", "3.0")
gi.require_version("Gdk", "3.0")
gi.require_version("WebKit2", "4.1")
from gi.repository import Gdk, GLib, Gtk, WebKit2  # noqa: E402

conf = sys.argv[1]
url = sys.argv[2]

win = Gtk.Window(title="sfrega-web")
win.set_decorated(False)
win.set_keep_above(True)
win.set_skip_taskbar_hint(True)
win.resize(320, 180)

web = WebKit2.WebView()
web.get_settings().set_enable_developer_extras(True)
win.add(web)
web.load_uri(url)

last = ""
ticks = 0


def poll():
    global last, ticks
    ticks += 1
    try:
        with open(conf, "r") as f:
            parts = f.read().split()
        if len(parts) < 5:
            raise ValueError("conf curta")
        x, y, w, h = (int(v) for v in parts[:4])
        u = parts[4]
    except Exception:
        Gtk.main_quit()
        return False
    if u != last:
        last = u
        web.load_uri(u)
    win.move(x, y)
    win.resize(max(w, 60), max(h, 40))
    # as janelas do sfrega tambem sao always-on-top: re-ergue a
    # webview periodicamente p/ ficar acima da janela Video
    if ticks % 4 == 0:
        try:
            subprocess.run(
                ["xdotool", "search", "--name", "^sfrega-web$", "windowraise"],
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                timeout=2,
            )
        except Exception:
            pass
    return True


def on_key(_w, e):
    if e.keyval == Gdk.KEY_Escape or (
        e.state & Gdk.ModifierType.CONTROL_MASK
        and e.keyval in (Gdk.KEY_w, Gdk.KEY_q)
    ):
        Gtk.main_quit()
        return True
    return False


win.connect("key-press-event", on_key)
win.show_all()
GLib.timeout_add(120, poll)
Gtk.main()
