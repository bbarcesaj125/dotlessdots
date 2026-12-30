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
import re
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


def _config_home() -> str:
    return os.environ.get("XDG_CONFIG_HOME") or os.path.join(
        os.path.expanduser("~"), ".config"
    )


def _read_text(path: str) -> str:
    try:
        with open(path, encoding="utf-8", errors="replace") as handle:
            return handle.read()
    except OSError:
        return ""


def _gtk_settings() -> dict[str, str]:
    """Read GtkSettings values (GTK4 first, then GTK3 as fallback)."""
    out: dict[str, str] = {}
    for sub in ("gtk-4.0", "gtk-3.0"):
        path = os.path.join(_config_home(), sub, "settings.ini")
        section = ""
        for raw in _read_text(path).splitlines():
            line = raw.strip()
            if not line or line.startswith(("#", ";")):
                continue
            if line.startswith("[") and line.endswith("]"):
                section = line[1:-1]
                continue
            if section != "Settings" or "=" not in line:
                continue
            key, value = line.split("=", 1)
            out.setdefault(key.strip(), value.strip())
    return out


def _prefer_gtk_platform_theme() -> None:
    """Use Qt's GTK platform theme for this app when the session only has
    qt6ct without a custom palette (Niri sets QT_QPA_PLATFORMTHEME=qt6ct).
    Must run before QApplication is constructed.
    """
    current = os.environ.get("QT_QPA_PLATFORMTHEME", "").strip().lower()
    if current not in ("", "qt6ct"):
        return
    gtk_settings = os.path.join(_config_home(), "gtk-3.0", "settings.ini")
    if not os.path.isfile(gtk_settings):
        return
    plugin_roots = ["/usr/lib/qt6/plugins", "/usr/lib64/qt6/plugins"]
    try:
        from PySide6.QtCore import QLibraryInfo

        plugin_roots.insert(
            0, QLibraryInfo.path(QLibraryInfo.LibraryPath.PluginsPath)
        )
    except Exception:
        pass
    if any(
        os.path.isfile(os.path.join(root, "platformthemes", "libqgtk3.so"))
        for root in plugin_roots
    ):
        os.environ["QT_QPA_PLATFORMTHEME"] = "gtk3"


def _blend(a: str, b: str, amount: float) -> str:
    ca, cb = QColor(a), QColor(b)
    return QColor(
        round(ca.red() * (1 - amount) + cb.red() * amount),
        round(ca.green() * (1 - amount) + cb.green() * amount),
        round(ca.blue() * (1 - amount) + cb.blue() * amount),
    ).name()


def _kde_icon_theme() -> str:
    path = os.path.join(_config_home(), "kdeglobals")
    section = ""
    for raw in _read_text(path).splitlines():
        line = raw.strip()
        if line.startswith("[") and line.endswith("]"):
            section = line[1:-1]
            continue
        if section == "Icons" and line.startswith("Theme="):
            return line.split("=", 1)[1].strip()
    return ""


def _available_icon_themes() -> set[str]:
    roots = [
        os.path.join(os.path.expanduser("~"), ".local", "share", "icons"),
        os.path.join(os.path.expanduser("~"), ".icons"),
        "/usr/share/icons",
        "/usr/local/share/icons",
    ]
    data_home = os.environ.get("XDG_DATA_HOME")
    if data_home:
        roots.append(os.path.join(data_home, "icons"))
    for data_dir in os.environ.get("XDG_DATA_DIRS", "").split(":"):
        if data_dir:
            roots.append(os.path.join(data_dir, "icons"))
    themes: set[str] = set()
    for root in roots:
        try:
            themes.update(os.listdir(root))
        except OSError:
            pass
    return themes


def _system_icon_theme(settings: dict[str, str]) -> str:
    candidates = []
    env_theme = os.environ.get("WJ_ICON_THEME") or os.environ.get("ICON_THEME")
    if env_theme:
        candidates.append(env_theme)
    if settings.get("gtk-icon-theme-name"):
        candidates.append(settings["gtk-icon-theme-name"])
    kde = _kde_icon_theme()
    if kde:
        candidates.append(kde)
    # Common dark-first desktop themes, then light fallbacks.
    candidates += [
        "Papirus-Dark",
        "breeze-dark",
        "Adwaita",
        "Papirus",
        "breeze",
        "hicolor",
    ]
    available = _available_icon_themes()
    for candidate in candidates:
        if candidate and candidate in available:
            return candidate
    return settings.get("gtk-icon-theme-name") or "hicolor"


def _system_font(settings: dict[str, str]) -> QFont | None:
    spec = settings.get("gtk-font-name", "").strip()
    if not spec:
        return None
    match = re.match(r"^(.*?)\s+([0-9]+(?:\.[0-9]+)?)$", spec)
    if not match:
        return QFont(spec)
    family, size = match.group(1).strip(), float(match.group(2))
    font = QFont(family)
    if size.is_integer():
        font.setPointSize(int(size))
    else:
        font.setPointSizeF(size)
    return font


def build_system_theme(
    app: QApplication,
) -> tuple[dict[str, str], bool, str, QFont | None]:
    """Derive the QML palette from Qt's active system theme (GTK3 plugin)."""
    settings = _gtk_settings()
    base_pal = QPalette(app.palette())

    def role(color_role: QPalette.ColorRole) -> str:
        color = base_pal.color(color_role)
        if not color.isValid():
            color = QColor("#000000")
        return color.name()

    prefer_dark = settings.get("gtk-application-prefer-dark-theme", "") in (
        "1",
        "true",
        "True",
    ) or "dark" in settings.get("gtk-theme-name", "").lower()
    try:
        scheme = app.styleHints().colorScheme()
        if scheme == Qt.ColorScheme.Dark:
            prefer_dark = True
        elif scheme == Qt.ColorScheme.Light:
            prefer_dark = False
    except Exception:
        pass

    qt_window = role(QPalette.ColorRole.Window)
    use_qt_palette = not (
        prefer_dark and QColor(qt_window).lightness() >= 128
    )
    if use_qt_palette:
        bg = qt_window
        fg = role(QPalette.ColorRole.WindowText)
        view_bg = role(QPalette.ColorRole.Base)
        view_fg = role(QPalette.ColorRole.Text)
        alt = role(QPalette.ColorRole.AlternateBase)
        button = role(QPalette.ColorRole.Button)
        button_text = role(QPalette.ColorRole.ButtonText)
        accent = role(QPalette.ColorRole.Highlight)
        accent_fg = role(QPalette.ColorRole.HighlightedText)
        mid = role(QPalette.ColorRole.Mid)
        placeholder = role(QPalette.ColorRole.PlaceholderText)
    else:
        # Fallback if Qt's GTK platform theme is unavailable.
        bg, view_bg, alt = "#232629", "#1b1c1d", "#202326"
        fg = view_fg = button_text = "#eff0f1"
        button = "#2f3337"
        accent = role(QPalette.ColorRole.Highlight)
        if QColor(accent).lightness() > 200:
            accent = "#3daee9"
        accent_fg = "#ffffff" if QColor(accent).lightness() < 128 else "#000000"
        mid = _blend(bg, fg, 0.32)
        placeholder = _blend(view_bg, fg, 0.52)

    dark = QColor(bg).lightness() < 128
    sidebar = alt if alt.lower() != bg.lower() else _blend(bg, fg, 0.06)
    card = alt if alt.lower() != view_bg.lower() else _blend(view_bg, fg, 0.06)
    colors = {
        "window": bg,
        "windowText": fg,
        "base": view_bg,
        "text": view_fg,
        "sidebar": sidebar,
        "card": card,
        "alternateBase": alt,
        "button": button,
        "buttonText": button_text,
        "highlight": accent,
        "highlightedText": accent_fg,
        "mid": mid,
        "placeholderText": placeholder,
        "hover": _blend(bg, accent, 0.16),
        "selected": accent,
        "selectedText": accent_fg,
        "rowAlt": alt,
        "border": _blend(bg, fg, 0.16),
    }

    pal = QPalette(base_pal)
    role_map = {
        QPalette.ColorRole.Window: colors["window"],
        QPalette.ColorRole.WindowText: colors["windowText"],
        QPalette.ColorRole.Base: colors["base"],
        QPalette.ColorRole.AlternateBase: colors["alternateBase"],
        QPalette.ColorRole.Text: colors["text"],
        QPalette.ColorRole.Button: colors["button"],
        QPalette.ColorRole.ButtonText: colors["buttonText"],
        QPalette.ColorRole.BrightText: "#ffffff" if dark else "#000000",
        QPalette.ColorRole.Highlight: colors["highlight"],
        QPalette.ColorRole.HighlightedText: colors["highlightedText"],
        QPalette.ColorRole.Mid: colors["mid"],
        QPalette.ColorRole.Dark: _blend(colors["window"], "#000000", 0.35),
        QPalette.ColorRole.Light: _blend(colors["window"], "#ffffff", 0.22),
        QPalette.ColorRole.PlaceholderText: colors["placeholderText"],
        QPalette.ColorRole.ToolTipBase: colors["card"],
        QPalette.ColorRole.ToolTipText: colors["windowText"],
        QPalette.ColorRole.Link: colors["highlight"],
        QPalette.ColorRole.LinkVisited: colors["highlight"],
    }
    for group in (QPalette.ColorGroup.Active, QPalette.ColorGroup.Inactive):
        for color_role, value in role_map.items():
            pal.setColor(group, color_role, QColor(value))
    for color_role in (
        QPalette.ColorRole.Window,
        QPalette.ColorRole.Base,
        QPalette.ColorRole.AlternateBase,
        QPalette.ColorRole.Button,
    ):
        pal.setColor(QPalette.ColorGroup.Disabled, color_role, QColor(role_map[color_role]))
    for color_role in (
        QPalette.ColorRole.WindowText,
        QPalette.ColorRole.Text,
        QPalette.ColorRole.ButtonText,
        QPalette.ColorRole.PlaceholderText,
    ):
        pal.setColor(
            QPalette.ColorGroup.Disabled, color_role, QColor(colors["placeholderText"])
        )
    pal.setColor(
        QPalette.ColorGroup.Disabled,
        QPalette.ColorRole.Highlight,
        QColor(_blend(colors["highlight"], colors["window"], 0.5)),
    )
    pal.setColor(
        QPalette.ColorGroup.Disabled,
        QPalette.ColorRole.HighlightedText,
        QColor(colors["highlightedText"]),
    )

    app.setPalette(pal)
    icon_theme = _system_icon_theme(settings)
    QIcon.setThemeName(icon_theme)
    try:
        QIcon.setFallbackThemeName("hicolor")
    except Exception:
        pass
    font = _system_font(settings)
    if font is not None:
        app.setFont(font)
    return colors, dark, icon_theme, font


class SystemTheme(QObject):
    """Exposes the resolved system palette to QML as colors."""

    changed = Signal()

    def __init__(self, colors: dict[str, str], dark: bool):
        super().__init__()
        self._colors = dict(colors)
        self._dark = dark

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
    sidebar = Property(str, lambda self: self._get("sidebar"), notify=changed)
    card = Property(str, lambda self: self._get("card"), notify=changed)
    border = Property(str, lambda self: self._get("border"), notify=changed)
    isDark = Property(bool, lambda self: self._dark, notify=changed)


_STANDARD_FALLBACKS = {
    "folder": "SP_DirIcon",
    "home": "SP_DirHomeIcon",
    "quickwatch": "SP_DirHomeIcon",
    "video": "SP_FileIcon",
    "back": "SP_ArrowBack",
    "forward": "SP_ArrowForward",
    "up": "SP_ArrowUp",
    "refresh": "SP_BrowserReload",
    "search": "SP_FileDialogContentsView",
    "clear": "SP_LineEditClearButton",
    "menu": "SP_TitleBarMenuButton",
    "view-grid": "SP_FileDialogListView",
    "view-list": "SP_FileDialogDetailedView",
    "sort": "SP_ArrowDown",
    "zoom-in": "SP_FileDialogContentsView",
    "zoom-out": "SP_FileDialogContentsView",
    "previews": "SP_FileDialogContentsView",
    "folders": "SP_DirIcon",
    "missing": "SP_MessageBoxWarning",
    "backup": "SP_DialogSaveButton",
    "config": "SP_FileDialogDetailedView",
    "shortcuts": "SP_ComputerIcon",
    "about": "SP_MessageBoxInformation",
    "quit": "SP_DialogCloseButton",
    "play": "SP_MediaPlay",
    "open": "SP_DirOpenIcon",
    "pin": "SP_FileDialogStart",
    "unpin": "SP_FileDialogStart",
    "favorite": "SP_DialogYesButton",
    "unfavorite": "SP_DialogNoButton",
    "done": "SP_DialogApplyButton",
    "undo": "SP_DialogResetButton",
    "warning": "SP_MessageBoxWarning",
    "recent": "SP_FileDialogListView",
    "pinned": "SP_DirLinkIcon",
    "favorites": "SP_DirIcon",
}


class IconProvider(QQuickImageProvider):
    """Serves system themed icons (with QStyle fallback) as image://icons/<id>."""

    THEME_NAMES = {
        "folder": ["folder", "inode-directory", "folder-open"],
        "home": ["user-home", "go-home"],
        "quickwatch": ["document-open-recent", "view-history", "folder-recent"],
        "video": ["video-x-generic", "video", "video-mp4", "video-display"],
        "back": ["go-previous"],
        "forward": ["go-next"],
        "up": ["go-up"],
        "refresh": ["view-refresh", "view-refresh-symbolic"],
        "search": ["edit-find", "edit-find-symbolic"],
        "clear": ["edit-clear", "window-close", "edit-clear-symbolic"],
        "menu": ["open-menu", "open-menu-symbolic"],
        "view-grid": ["view-grid", "view-grid-symbolic"],
        "view-list": ["view-list-details", "view-list-details-symbolic"],
        "sort": ["view-sort-ascending", "view-sort-ascending-symbolic"],
        "zoom-in": ["zoom-in", "zoom-in-symbolic"],
        "zoom-out": ["zoom-out", "zoom-out-symbolic"],
        "previews": ["view-preview", "image-x-generic", "view-preview-symbolic"],
        "folders": ["folder", "inode-directory"],
        "missing": ["show-hidden", "dialog-warning", "view-hidden"],
        "backup": ["document-save", "drive-harddisk", "document-save-symbolic"],
        "config": ["configure", "document-edit", "preferences-system"],
        "shortcuts": ["input-keyboard", "preferences-desktop-keyboard"],
        "about": ["help-about", "help-about-symbolic"],
        "quit": ["application-exit", "window-close"],
        "play": ["media-playback-start", "media-playback-start-symbolic"],
        "open": ["folder-open", "folder"],
        "pin": ["pin", "window-pin", "bookmark-new"],
        "unpin": ["window-pin", "pin"],
        "favorite": ["starred", "non-starred"],
        "unfavorite": ["non-starred", "starred"],
        "done": ["dialog-ok", "checkmark", "dialog-ok-symbolic"],
        "undo": ["edit-undo", "edit-undo-symbolic"],
        "warning": ["dialog-warning", "dialog-warning-symbolic"],
        "recent": ["document-open-recent", "folder-recent"],
        "pinned": ["folder-bookmark", "pin"],
        "favorites": ["folder-favorites", "starred"],
    }
    GLYPHS = {
        "folder": "\U0001F4C1",
        "home": "\U0001F3E0",
        "quickwatch": "\U0001F552",
        "video": "\u25B6",
        "back": "\u2190",
        "forward": "\u2192",
        "up": "\u2191",
        "refresh": "\u21BB",
        "search": "\U0001F50D",
        "clear": "\u2715",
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

    _prefer_gtk_platform_theme()
    QQuickStyle.setStyle("Fusion")
    app = QApplication(sys.argv)
    app.setApplicationName("wj-qt")
    app.setDesktopFileName("wj-qt")
    colors, dark, _icon_theme, _font = build_system_theme(app)

    engine = QQmlApplicationEngine()
    theme = SystemTheme(colors, dark)
    bridge = Bridge(find_wj())
    # Keep context objects alive until the QML engine is torn down so
    # window bindings don't hit deleted objects on shutdown.
    theme.setParent(app)
    bridge.setParent(app)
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
