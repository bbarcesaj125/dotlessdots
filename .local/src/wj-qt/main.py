#!/usr/bin/env python3
"""wj-qt - Qt Quick (QML) browser for the wj watch journal.

All journal logic (folder rows, recursive search, sorting, per-folder prefs,
thumbnails, mpv launch) stays in the Go `wj` binary and is reached through
its hidden `_ui` JSON commands. This file only bridges requests and supplies
the system palette/icon provider to QML.
"""
from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import threading

from PySide6.QtCore import Property, QObject, QSize, Qt, QUrl, Signal, Slot
from PySide6.QtGui import QColor, QFont, QGuiApplication, QIcon, QPainter, QPalette, QPixmap
from PySide6.QtQml import QQmlApplicationEngine
from PySide6.QtQuick import QQuickImageProvider
from PySide6.QtQuickControls2 import QQuickStyle
from PySide6.QtWidgets import QApplication, QStyle


def find_wj() -> str:
    override = os.environ.get("WJ_BIN")
    if override:
        return override
    found = shutil.which("wj")
    if found:
        return found
    return os.path.expanduser("~/.local/bin/wj")


def config_path() -> str:
    override = os.environ.get("WJ_CONFIG")
    if override:
        return os.path.expanduser(override)
    base = os.environ.get("XDG_CONFIG_HOME")
    if not base:
        base = os.path.join(os.path.expanduser("~"), ".config")
    return os.path.join(base, "wj", "config.toml")


class Bridge(QObject):
    """Runs `wj _ui <method>` calls on daemon threads and emits JSON replies."""

    response = Signal(int, str)

    def __init__(self, wj_path: str):
        super().__init__()
        self.wj = wj_path
        self._next = 1
        self._lock = threading.Lock()
        self._thumb_sem = threading.Semaphore(4)

    @Slot(str, str, result=int)
    def call(self, method: str, params_json: str) -> int:
        try:
            params = json.loads(params_json) if params_json else {}
            if not isinstance(params, dict):
                params = {}
        except Exception:
            params = {}
        with self._lock:
            request_id = self._next
            self._next += 1
        threading.Thread(
            target=self._run, args=(request_id, method, params), daemon=True
        ).start()
        return request_id

    def _argv(self, method: str, p: dict) -> list[str] | None:
        wj = self.wj
        if method == "folder":
            args = [
                wj, "_ui", "folder",
                "--dir=" + str(p.get("dir", "")),
                "--query=" + str(p.get("query", "")),
                "--show-folders=" + ("1" if p.get("show_folders", True) else "0"),
                "--show-missing=" + ("1" if p.get("show_missing", False) else "0"),
            ]
            if p.get("sort"):
                args.append("--sort=" + str(p["sort"]))
            return args
        if method in ("dirs", "config", "backup"):
            return [wj, "_ui", method]
        if method == "set-sort":
            return [wj, "_ui", "set-sort",
                    "--dir=" + str(p.get("dir", "")),
                    "--mode=" + str(p.get("mode", ""))]
        if method == "set-config":
            return [wj, "_ui", "set-config",
                    "--key=" + str(p.get("key", "")),
                    "--value=" + str(p.get("value", ""))]
        if method == "toggle":
            return [wj, "_ui", "toggle",
                    "--field=" + str(p.get("field", "")),
                    "--dir=" + str(p.get("dir", ""))]
        if method in ("thumb", "play", "done", "undo"):
            return [wj, "_ui", method, "--file=" + str(p.get("file", ""))]
        return None

    def _run(self, request_id: int, method: str, params: dict) -> None:
        argv = self._argv(method, params)
        if argv is None:
            self.response.emit(request_id, json.dumps({"error": "unknown method: " + method}))
            return
        sem = self._thumb_sem if method == "thumb" else None
        try:
            if sem:
                sem.acquire()
            try:
                timeout = None if method == "play" else 120
                proc = subprocess.run(argv, capture_output=True, text=True, timeout=timeout)
            finally:
                if sem:
                    sem.release()
            out = proc.stdout.strip()
            data = None
            if out:
                try:
                    data = json.loads(out)
                except Exception:
                    data = None
            if data is None:
                err = proc.stderr.strip() or ("command failed: " + " ".join(argv))
                data = {"error": err}
            self.response.emit(request_id, json.dumps(data))
        except Exception as exc:  # noqa: BLE001
            self.response.emit(request_id, json.dumps({"error": str(exc)}))


class SystemTheme(QObject):
    """Exposes the current Qt/system palette to QML as colors."""

    changed = Signal()

    def __init__(self):
        super().__init__()
        self._colors: dict[str, str] = {"window": "#000000", "windowText": "#ffffff"}
        self._dark = True
        self._refresh()
        app = QGuiApplication.instance()
        if app is not None:
            app.paletteChanged.connect(self._refresh)
            try:
                app.styleHints().colorSchemeChanged.connect(self._refresh)
            except Exception:
                pass

    def _refresh(self) -> None:
        app = QGuiApplication.instance()
        pal = app.palette() if app is not None else QPalette()

        def color(role: QPalette.ColorRole) -> str:
            c = pal.color(role)
            if not c.isValid():
                c = QColor("#000000")
            return c.name(QColor.NameFormat.HexRgb)

        colors = {
            "window": color(QPalette.ColorRole.Window),
            "windowText": color(QPalette.ColorRole.WindowText),
            "base": color(QPalette.ColorRole.Base),
            "alternateBase": color(QPalette.ColorRole.AlternateBase),
            "text": color(QPalette.ColorRole.Text),
            "button": color(QPalette.ColorRole.Button),
            "buttonText": color(QPalette.ColorRole.ButtonText),
            "highlight": color(QPalette.ColorRole.Highlight),
            "highlightedText": color(QPalette.ColorRole.HighlightedText),
            "mid": color(QPalette.ColorRole.Mid),
            "placeholderText": color(QPalette.ColorRole.PlaceholderText),
        }

        def blend(a: str, b: str, amount: float) -> str:
            ca, cb = QColor(a), QColor(b)
            return QColor(
                round(ca.red() * (1 - amount) + cb.red() * amount),
                round(ca.green() * (1 - amount) + cb.green() * amount),
                round(ca.blue() * (1 - amount) + cb.blue() * amount),
            ).name()

        colors["hover"] = blend(colors["window"], colors["highlight"], 0.16)
        colors["selected"] = colors["highlight"]
        colors["selectedText"] = colors["highlightedText"]
        colors["rowAlt"] = colors["alternateBase"]
        self._dark = QColor(colors["window"]).lightness() < 128
        self._colors = colors
        self.changed.emit()

    def _get(self, key: str) -> str:
        return self._colors.get(key, "#000000")

    window = Property(str, lambda self: self._get("window"), notify=changed)
    windowText = Property(str, lambda self: self._get("windowText"), notify=changed)
    base = Property(str, lambda self: self._get("base"), notify=changed)
    alternateBase = Property(str, lambda self: self._get("alternateBase"), notify=changed)
    text = Property(str, lambda self: self._get("text"), notify=changed)
    button = Property(str, lambda self: self._get("button"), notify=changed)
    buttonText = Property(str, lambda self: self._get("buttonText"), notify=changed)
    highlight = Property(str, lambda self: self._get("highlight"), notify=changed)
    highlightedText = Property(str, lambda self: self._get("highlightedText"), notify=changed)
    mid = Property(str, lambda self: self._get("mid"), notify=changed)
    placeholderText = Property(str, lambda self: self._get("placeholderText"), notify=changed)
    hover = Property(str, lambda self: self._get("hover"), notify=changed)
    selected = Property(str, lambda self: self._get("selected"), notify=changed)
    selectedText = Property(str, lambda self: self._get("selectedText"), notify=changed)
    rowAlt = Property(str, lambda self: self._get("rowAlt"), notify=changed)
    isDark = Property(bool, lambda self: self._dark, notify=changed)


_STANDARD_FALLBACKS = {
    "folder": "SP_DirIcon",
    "home": "SP_DirHomeIcon",
    "video": "SP_FileIcon",
    "back": "SP_ArrowBack",
    "forward": "SP_ArrowForward",
    "up": "SP_ArrowUp",
    "refresh": "SP_BrowserReload",
    "search": "SP_FileDialogContentsView",
    "menu": "SP_TitleBarMenuButton",
}


class IconProvider(QQuickImageProvider):
    """Serves system themed icons (with QStyle fallback) as image://icons/<id>."""

    THEME_NAMES = {
        "folder": ["folder", "inode-directory"],
        "home": ["user-home", "go-home"],
        "video": ["video-x-generic", "video"],
        "back": ["go-previous"],
        "forward": ["go-next"],
        "up": ["go-up"],
        "refresh": ["view-refresh"],
        "search": ["edit-find"],
        "menu": ["open-menu"],
    }
    GLYPHS = {
        "folder": "\U0001F4C1",
        "home": "\U0001F3E0",
        "video": "\u25B6",
        "back": "\u2190",
        "forward": "\u2192",
        "up": "\u2191",
        "refresh": "\u21BB",
        "search": "\U0001F50D",
        "menu": "\u2630",
    }

    def __init__(self):
        super().__init__(QQuickImageProvider.ImageType.Pixmap)
        self._cache: dict[tuple[str, int, int], QPixmap] = {}

    def requestPixmap(self, icon_id, size, requested_size):
        width = requested_size.width() if requested_size.width() > 0 else 64
        height = requested_size.height() if requested_size.height() > 0 else 64
        if width <= 0:
            width = 64
        if height <= 0:
            height = 64
        key = (icon_id, width, height)
        pixmap = self._cache.get(key)
        if pixmap is None:
            pixmap = self._make(icon_id, width, height)
            self._cache[key] = pixmap
        try:
            size.setWidth(pixmap.width())
            size.setHeight(pixmap.height())
        except Exception:
            pass
        return pixmap

    def _make(self, icon_id: str, width: int, height: int) -> QPixmap:
        icon = QIcon()
        for name in self.THEME_NAMES.get(icon_id, [icon_id]):
            icon = QIcon.fromTheme(name)
            if not icon.isNull():
                break
        if icon.isNull():
            fallback = _STANDARD_FALLBACKS.get(icon_id, "SP_FileIcon")
            app = QApplication.instance()
            style = app.style() if app is not None else None
            enum = getattr(QStyle.StandardPixmap, fallback, QStyle.StandardPixmap.SP_FileIcon)
            if style is not None:
                icon = style.standardIcon(enum)
        pixmap = icon.pixmap(QSize(width, height))
        if pixmap.isNull() or pixmap.width() == 0:
            pixmap = QPixmap(width, height)
            pixmap.fill(Qt.GlobalColor.transparent)
            painter = QPainter(pixmap)
            painter.setRenderHint(QPainter.RenderHint.Antialiasing)
            font = QFont()
            font.setPixelSize(int(min(width, height) * 0.75))
            painter.setFont(font)
            color = QGuiApplication.palette().color(QPalette.ColorRole.WindowText)
            painter.setPen(color)
            painter.drawText(pixmap.rect(), Qt.AlignmentFlag.AlignCenter, self.GLYPHS.get(icon_id, "?"))
            painter.end()
        return pixmap


def main() -> int:
    args = [a for a in sys.argv[1:] if not a.startswith("-")]
    initial_dir = ""
    if args:
        path = os.path.abspath(os.path.expanduser(args[0]))
        if os.path.isfile(path):
            path = os.path.dirname(path)
        if os.path.isdir(path):
            initial_dir = os.path.realpath(path)

    QQuickStyle.setStyle("Fusion")
    app = QApplication(sys.argv)
    app.setApplicationName("wj-qt")
    app.setDesktopFileName("wj-qt")

    engine = QQmlApplicationEngine()
    theme = SystemTheme()
    bridge = Bridge(find_wj())
    engine.addImageProvider("icons", IconProvider())
    ctx = engine.rootContext()
    ctx.setContextProperty("bridge", bridge)
    ctx.setContextProperty("theme", theme)
    ctx.setContextProperty("configPath", config_path())
    ctx.setContextProperty("initialDir", initial_dir)

    qml_path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "Main.qml")
    engine.load(QUrl.fromLocalFile(qml_path))
    if not engine.rootObjects():
        return 1
    return app.exec()


if __name__ == "__main__":
    sys.exit(main())
