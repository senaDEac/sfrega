#!/usr/bin/env python3
# Janela Video do sfrega: GTK3 + WebKit2, janela normal decorada
# (movel, redimensionavel, fecha pelo X). O Go liga/desliga via
# arquivo de conf com a URL — conf ausente = sai. A geometria e
# gravada em <conf>.geom a cada ~1s e restaurada na abertura.
import os
import sys

import gi

gi.require_version("Gtk", "3.0")
gi.require_version("Gdk", "3.0")
gi.require_version("WebKit2", "4.1")
from gi.repository import Gdk, GLib, Gtk, WebKit2  # noqa: E402

conf = sys.argv[1]
url = sys.argv[2]
geom = conf + ".geom"

win = Gtk.Window(title="Video")
win.set_default_size(640, 400)
win.set_keep_above(True)

# restaura geometria da sessao anterior
try:
    with open(geom, "r") as f:
        gx, gy, gw, gh = (int(v) for v in f.read().split()[:4])
    win.move(gx, gy)
    win.resize(gw, gh)
except Exception:
    pass

web = WebKit2.WebView()
web.get_settings().set_enable_developer_extras(True)
win.add(web)
web.load_uri(url)

# ponte JS -> Python: a página manda "r<dx>,<dy>" ao arrastar o
# triângulo de resize; redimensiona a janela GTK
ucm = web.get_user_content_manager()
ucm.register_script_message_handler("sfrega")


def on_msg(_w, msg):
    try:
        s = msg.to_string()
    except Exception:
        try:
            s = msg.get_js_value().to_string()
        except Exception:
            return
    if not s.startswith("r"):
        return
    try:
        dx, dy = (int(v) for v in s[1:].split(","))
    except Exception:
        return
    w, h = win.get_size()
    win.resize(max(220, w + dx), max(140, h + dy))


web.connect("user-message-received", on_msg)

last = ""
ticks = 0
last_geom = ""


def save_geom():
    global last_geom
    try:
        x, y = win.get_position()
        w, h = win.get_size()
        if w < 60 or h < 40:
            return
        line = "%d %d %d %d" % (x, y, w, h)
        if line != last_geom:
            last_geom = line
            with open(geom, "w") as f:
                f.write(line + "\n")
    except Exception:
        pass


def poll():
    global last, ticks, last_geom
    ticks += 1
    # órfão: o sfrega morreu (signal/kill) sem remover o conf
    if os.getppid() == 1:
        Gtk.main_quit()
        return False
    try:
        with open(conf, "r") as f:
            u = f.read().strip()
        if not u:
            raise ValueError("conf vazia")
    except Exception:
        Gtk.main_quit()
        return False
    if u != last:
        last = u
        web.load_uri(u)
    if ticks % 8 == 0:
        save_geom()
    return True


def on_key(_w, e):
    if e.keyval == Gdk.KEY_Escape:
        Gtk.main_quit()
        return True
    return False


win.connect("key-press-event", on_key)
win.connect("destroy", lambda *_: Gtk.main_quit())
win.show_all()
GLib.timeout_add(120, poll)
Gtk.main()
