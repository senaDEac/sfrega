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

# Moldura "quadro" com sprites PLEDIT — por ora só a linha superior
# (cantos fixos + preenchimento elástico que estica no resize).
JS = r"""
(function () {
  if (window.__sfregaQuadro) return;
  window.__sfregaQuadro = 1;
  var A = 'https://iptv.studioiconplace.com/assets/sfrega/';
  function build() {
    if (!document.body || document.getElementById('sfQuadroTop')) return;
    var css =
      '#sfQuadroTop{position:fixed;top:0;left:0;right:0;height:15px;z-index:2147483647;' +
      'display:flex;pointer-events:none}' +
      '.sfq{height:15px;background-repeat:no-repeat}' +
      '#sfqTl{width:7px;background-image:url(' + A + 'q_tl.png);background-size:100% 100%}' +
      '#sfqT2{width:5px;background-image:url(' + A + 'q_t2.png);background-size:100% 100%}' +
      '#sfqT3{width:51px;background-image:url(' + A + 'q_t3.png);background-size:100% 100%}' +
      '#sfqFill{flex:1;background-image:url(' + A + 'q_fill.png);background-size:100% 100%}' +
      '#sfqTr{width:23px;background-image:url(' + A + 'q_tr.png);background-size:100% 100%}';
    var st = document.createElement('style');
    st.textContent = css;
    document.head.appendChild(st);
    var q = document.createElement('div');
    q.id = 'sfQuadroTop';
    q.innerHTML =
      '<div class="sfq" id="sfqTl"></div><div class="sfq" id="sfqT2"></div>' +
      '<div class="sfq" id="sfqT3"></div><div class="sfq" id="sfqFill"></div>' +
      '<div class="sfq" id="sfqTr"></div>';
    document.body.appendChild(q);
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', build);
  } else {
    build();
  }
})();
"""

um = web.get_user_content_manager()
um.add_script(WebKit2.UserScript.new(
    JS, WebKit2.UserContentInjectedFrames.TOP_FRAME,
    WebKit2.UserScriptInjectionTime.START, None, None))

web.load_uri(url)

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
