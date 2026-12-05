#!/usr/bin/env python3
# Janela Video do sfrega: GTK3 + WebKit2 sem decoracao de WM — a
# moldura e desenhada por um overlay HTML injetado na pagina, com os
# mesmos sprites das janelas Gio (PLEDIT p/ barra, TITLEBAR p/ botoes).
# Botoes/drag/redimensionamento voltam ao python via
# window.webkit.messageHandlers.sfrega. O Go liga/desliga via conf
# com a URL; geometria persiste em <conf>.geom.
import json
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
win.set_decorated(False)
win.set_default_size(640, 400)
win.set_size_request(220, 140)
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

A = "https://iptv.studioiconplace.com/assets/sfrega/"

JS = r"""
(function () {
  if (window.__sfregaFrame) return;
  window.__sfregaFrame = 1;
  var A = 'https://iptv.studioiconplace.com/assets/sfrega/';
  function post(o) {
    try { window.webkit.messageHandlers.sfrega.postMessage(o); } catch (e) {}
  }
  function build() {
    if (!document.body || document.getElementById('sfBar')) return;
    var css =
      '#sfBar{position:fixed;top:0;left:0;right:0;height:20px;z-index:2147483647;' +
      'background:url(' + A + 'bar.png) left top/100% 20px no-repeat;' +
      'display:flex;align-items:center;cursor:move;user-select:none;-webkit-user-select:none}' +
      '#sfIcon{width:16px;height:16px;margin:2px 5px;background:url(' + A + 'icon.png) center/contain no-repeat;flex:none}' +
      '#sfTitle{color:#f2f2f2;font:11px Tahoma,sans-serif;text-shadow:1px 1px 0 #000;' +
      'flex:1;white-space:nowrap;overflow:hidden}' +
      '.sfBtn{width:11px;height:11px;margin:0 2px;cursor:pointer;flex:none}' +
      '#sfMin{background:url(' + A + 'min.png) center/contain no-repeat}' +
      '#sfMin:active{background-image:url(' + A + 'min_dn.png)}' +
      '#sfSize{background:url(' + A + 'size.png) center/contain no-repeat}' +
      '#sfSize:active{background-image:url(' + A + 'size_dn.png)}' +
      '#sfClose{background:url(' + A + 'close.png) center/contain no-repeat}' +
      '#sfClose:active{background-image:url(' + A + 'close_dn.png)}' +
      '.sfEdge{position:fixed;z-index:2147483646}' +
      '#sfE_n{top:0;left:8px;right:8px;height:6px;cursor:n-resize}' +
      '#sfE_s{bottom:0;left:8px;right:8px;height:6px;cursor:s-resize}' +
      '#sfE_w{left:0;top:8px;bottom:8px;width:6px;cursor:w-resize}' +
      '#sfE_e{right:0;top:8px;bottom:8px;width:6px;cursor:e-resize}' +
      '#sfE_nw{left:0;top:0;width:8px;height:8px;cursor:nw-resize}' +
      '#sfE_ne{right:0;top:0;width:8px;height:8px;cursor:ne-resize}' +
      '#sfE_sw{left:0;bottom:0;width:8px;height:8px;cursor:sw-resize}' +
      '#sfE_se{right:0;bottom:0;width:8px;height:8px;cursor:se-resize}';
    var st = document.createElement('style');
    st.textContent = css;
    document.head.appendChild(st);

    var bar = document.createElement('div');
    bar.id = 'sfBar';
    bar.innerHTML =
      '<div id="sfIcon"></div><div id="sfTitle">Video</div>' +
      '<div class="sfBtn" id="sfMin"></div>' +
      '<div class="sfBtn" id="sfSize"></div>' +
      '<div class="sfBtn" id="sfClose"></div>';
    document.body.appendChild(bar);

    var edges = ['n', 's', 'w', 'e', 'nw', 'ne', 'sw', 'se'];
    edges.forEach(function (e) {
      var d = document.createElement('div');
      d.id = 'sfE_' + e;
      d.className = 'sfEdge';
      d.addEventListener('mousedown', function (ev) {
        ev.preventDefault(); ev.stopPropagation();
        rsz = { e: e, x: ev.screenX, y: ev.screenY,
                w: window.innerWidth, h: window.innerHeight };
      });
      document.body.appendChild(d);
    });

    ['sfMin', 'sfSize', 'sfClose'].forEach(function (id) {
      document.getElementById(id).addEventListener('click', function (ev) {
        ev.preventDefault(); ev.stopPropagation();
        post({ t: 'act', a: id === 'sfMin' ? 'min' : id === 'sfSize' ? 'max' : 'close' });
      });
    });

    bar.addEventListener('mousedown', function (ev) {
      if (ev.target.classList && ev.target.classList.contains('sfBtn')) return;
      ev.preventDefault();
      drag = { x: ev.screenX, y: ev.screenY };
    });

    var drag = null, rsz = null, lastPost = 0;
    function flush(o) {
      var n = Date.now();
      if (n - lastPost < 30) return;
      lastPost = n;
      post(o);
    }
    window.addEventListener('mousemove', function (ev) {
      if (drag) {
        flush({ t: 'mv', dx: ev.screenX - drag.x, dy: ev.screenY - drag.y });
        drag.x = ev.screenX; drag.y = ev.screenY;
      }
      if (rsz) {
        var dx = ev.screenX - rsz.x, dy = ev.screenY - rsz.y;
        var w = rsz.w, h = rsz.h;
        if (rsz.e.indexOf('e') >= 0) w = rsz.w + dx;
        if (rsz.e.indexOf('s') >= 0) h = rsz.h + dy;
        if (rsz.e.indexOf('w') >= 0) w = rsz.w - dx;
        if (rsz.e.indexOf('n') >= 0) h = rsz.h - dy;
        if (w < 220) w = 220;
        if (h < 140) h = 140;
        flush({ t: 'rs', w: Math.round(w), h: Math.round(h) });
      }
    });
    window.addEventListener('mouseup', function () { drag = null; rsz = null; });
  }
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', build);
  } else {
    build();
  }
})();
"""

um = web.get_user_content_manager()
um.register_script_message_handler("sfrega")
um.add_script(WebKit2.UserScript.new(
    JS, WebKit2.UserContentInjectedFrames.TOP_FRAME,
    WebKit2.UserScriptInjectionTime.START, None, None))


def on_msg(_w, msg):
    try:
        if msg.get_name() != "sfrega":
            return
        params = msg.get_parameters()
        s = params.to_json(0) if params is not None else ""
        m = json.loads(s)
    except Exception:
        return
    t = m.get("t")
    if t == "mv":
        x, y = win.get_position()
        win.move(x + int(m.get("dx", 0)), y + int(m.get("dy", 0)))
    elif t == "rs":
        win.resize(max(220, int(m.get("w", 400))), max(140, int(m.get("h", 300))))
    elif t == "act":
        a = m.get("a")
        if a == "close":
            Gtk.main_quit()
        elif a == "min":
            win.iconify()
        elif a == "max":
            if win.is_maximized():
                win.unmaximize()
            else:
                win.maximize()


web.connect("user-message-received", on_msg)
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
