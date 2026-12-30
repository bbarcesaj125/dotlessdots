import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ApplicationWindow {
    id: root
    visible: true
    width: 1280
    height: 820
    minimumWidth: 860
    minimumHeight: 520
    color: theme.window
    title: "wj" + (currentDir === "" ? " — Quick Watch" : " — " + folderName(currentDir))

    palette.window: theme.window
    palette.windowText: theme.windowText
    palette.base: theme.base
    palette.alternateBase: theme.alternateBase
    palette.text: theme.text
    palette.button: theme.button
    palette.buttonText: theme.buttonText
    palette.highlight: theme.highlight
    palette.highlightedText: theme.highlightedText
    palette.placeholderText: theme.placeholderText

    // ---------------------------------------------------------------------
    // State
    // ---------------------------------------------------------------------
    property string currentDir: ""
    property var rows: []
    property var quickDirs: []
    property string queryText: ""
    property string effectiveQuery: ""
    property bool showFolders: true
    property bool showMissing: false
    property bool defaultShowMissing: false
    property string defaultFolderSort: "mtime"
    property string sortMode: "mtime"
    property bool previewsOn: true
    property string viewMode: "icons"
    property int zoomStep: 1
    property var backStack: []
    property var forwardStack: []
    property var pending: ({})
    property var thumbUrls: ({})
    property var thumbPending: ({})
    property var thumbFailed: ({})
    property bool loadingFolder: false
    property int folderSeq: 0
    property string statusMessage: ""
    property var contextItem: null
    property var activeContextMenu: null
    property string infoTitle: ""
    property string infoText: ""

    readonly property var zoomWidths: [170, 230, 300]
    readonly property int tileW: zoomWidths[zoomStep]
    readonly property bool quickWatchView: currentDir === ""

    // ---------------------------------------------------------------------
    // Reusable buttons
    // ---------------------------------------------------------------------
    component IconBtn: ToolButton {
        id: ib
        property string iconId: ""
        implicitWidth: 34
        implicitHeight: 32
        flat: true
        background: Rectangle {
            radius: 5
            color: ib.down ? theme.selected : (ib.hovered ? theme.hover : "transparent")
        }
        contentItem: Image {
            source: "image://icons/" + ib.iconId
            sourceSize.width: 18
            sourceSize.height: 18
            width: 18
            height: 18
            anchors.centerIn: parent
            fillMode: Image.PreserveAspectFit
            opacity: ib.enabled ? 1.0 : 0.35
        }
    }

    component FlatBtn: ToolButton {
        id: fb
        flat: true
        implicitHeight: 32
        leftPadding: 10
        rightPadding: 10
        background: Rectangle {
            radius: 5
            color: fb.down ? theme.selected : (fb.hovered ? theme.hover : "transparent")
        }
        contentItem: Text {
            text: fb.text
            color: fb.down ? theme.selectedText : theme.windowText
            font.pixelSize: 13
            verticalAlignment: Text.AlignVCenter
            horizontalAlignment: Text.AlignHCenter
            elide: Text.ElideRight
        }
    }

    // ---------------------------------------------------------------------
    // Backend bridge + helpers
    // ---------------------------------------------------------------------
    Connections {
        target: bridge
        function onResponse(id, payload) {
            var cb = root.pending[id]
            if (!cb)
                return
            delete root.pending[id]
            var data
            try {
                data = JSON.parse(payload)
            } catch (e) {
                data = { error: "Invalid response from wj" }
            }
            cb(data)
        }
    }

    function req(method, params, cb) {
        var id = bridge.call(method, JSON.stringify(params || {}))
        root.pending[id] = cb
        return id
    }

    function flash(msg) {
        root.statusMessage = msg
        toastTimer.restart()
    }

    function fileUrl(path) {
        if (!path)
            return ""
        return "file://" + path.split("/").map(encodeURIComponent).join("/")
    }

    function folderName(path) {
        if (!path)
            return ""
        var p = path.replace(/\/+$/, "")
        var i = p.lastIndexOf("/")
        return i >= 0 ? p.substring(i + 1) : p
    }

    function parentDir(path) {
        if (!path)
            return ""
        var p = path.replace(/\/+$/, "")
        if (p === "" || p === "/")
            return "/"
        var i = p.lastIndexOf("/")
        return i <= 0 ? "/" : p.substring(0, i)
    }

    function breadcrumbs() {
        if (root.currentDir === "")
            return [{ name: "Quick Watch", path: "" }]
        var parts = root.currentDir.split("/").filter(function(x) { return x.length > 0 })
        var out = [{ name: "/", path: "/" }]
        var acc = ""
        for (var i = 0; i < parts.length; i++) {
            acc += "/" + parts[i]
            out.push({ name: parts[i], path: acc })
        }
        return out
    }

    function escapeHtml(s) {
        return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
    }

    function highlightHtml(text, hits, selected) {
        var chars = Array.from(String(text))
        if (!hits || hits.length === 0)
            return escapeHtml(text)
        var hitSet = {}
        for (var i = 0; i < hits.length; i++)
            hitSet[hits[i]] = true
        var out = ""
        var inHit = false
        for (var j = 0; j < chars.length; j++) {
            var isHit = !!hitSet[j]
            if (isHit !== inHit) {
                out += isHit ? "<b><u>" : "</u></b>"
                inHit = isHit
            }
            out += escapeHtml(chars[j])
        }
        if (inHit)
            out += "</u></b>"
        return out
    }

    function sidebarEntries() {
        var out = []
        var groups = [["pinned", "Pinned"], ["favorite", "Favorites"], ["recent", "Recent"]]
        for (var g = 0; g < groups.length; g++) {
            var key = groups[g][0]
            var list = []
            for (var i = 0; i < root.quickDirs.length; i++) {
                if (root.quickDirs[i].group === key)
                    list.push(root.quickDirs[i])
            }
            if (list.length > 0) {
                out.push({ header: true, title: groups[g][1] })
                for (var k = 0; k < list.length; k++)
                    out.push({ header: false, dir: list[k] })
            }
        }
        return out
    }

    function dirToRow(d) {
        return {
            key: d.path,
            kind: "folder",
            name: d.name,
            rel_dir: "",
            status: d.missing ? "! missing" : (d.latest_status ? d.latest_status : "· no plays"),
            state: d.missing ? "missing" : (d.latest_state ? d.latest_state : "none"),
            thumb: "",
            missing: !!d.missing,
            pinned: !!d.pinned,
            favorite: !!d.favorite,
            when: d.when || "—",
            isQuick: true
        }
    }

    function displayName(item) {
        var prefix = ""
        if (item.isQuick) {
            if (item.pinned)
                prefix += "📌 "
            if (item.favorite)
                prefix += "★ "
        }
        return prefix + item.name
    }

    function displayStatus(item) {
        return item.status || ""
    }

    function statusColor(item) {
        if (item.state === "progress")
            return theme.highlight
        if (item.state === "missing")
            return theme.windowText
        if (item.state === "finished")
            return theme.windowText
        return theme.placeholderText
    }

    // ---------------------------------------------------------------------
    // Requests / loading
    // ---------------------------------------------------------------------
    function loadDirs(cb) {
        root.req("dirs", {}, function(data) {
            if (data && !data.error) {
                root.quickDirs = data.folders || []
                if (root.currentDir === "")
                    root.rows = root.quickDirs.map(root.dirToRow)
            }
            if (cb)
                cb()
        })
    }

    function loadQuickWatchRows() {
        root.rows = root.quickDirs.map(root.dirToRow)
        root.queryText = ""
        root.effectiveQuery = ""
        root.loadingFolder = false
    }

    function loadQuickWatch() {
        root.loadingFolder = true
        root.loadQuickWatchRows()
        root.loadDirs()
    }

    function loadFolder() {
        if (root.currentDir === "") {
            root.loadQuickWatchRows()
            return
        }
        var seq = ++root.folderSeq
        var dir = root.currentDir
        var q = root.effectiveQuery
        root.loadingFolder = true
        root.req("folder", {
            dir: dir,
            query: q,
            show_folders: root.showFolders,
            show_missing: root.showMissing
        }, function(data) {
            if (seq !== root.folderSeq || root.currentDir !== dir)
                return
            root.loadingFolder = false
            if (data.error) {
                root.flash(data.error)
                return
            }
            root.rows = data.rows || []
            root.sortMode = data.sort || "mtime"
        })
    }

    function loadCurrent() {
        if (root.currentDir === "")
            root.loadQuickWatchRows()
        else
            root.loadFolder()
    }

    function refreshCurrent() {
        root.thumbFailed = ({})
        root.loadDirs()
        if (root.currentDir === "")
            root.loadQuickWatchRows()
        else
            root.loadFolder()
    }

    function openFolder(path) {
        if (!path || root.currentDir === path)
            return
        var bs = root.backStack.slice()
        bs.push(root.currentDir)
        root.backStack = bs
        root.forwardStack = []
        root.currentDir = path
        root.queryText = ""
        root.effectiveQuery = ""
        searchTimer.stop()
        root.loadFolder()
        root.loadDirs()
    }

    function openQuickWatch() {
        if (root.currentDir === "")
            return
        var bs = root.backStack.slice()
        bs.push(root.currentDir)
        root.backStack = bs
        root.forwardStack = []
        root.currentDir = ""
        root.queryText = ""
        root.effectiveQuery = ""
        searchTimer.stop()
        root.folderSeq++
        root.loadQuickWatch()
    }

    function goBack() {
        if (root.backStack.length === 0)
            return
        var bs = root.backStack.slice()
        var prev = bs.pop()
        root.backStack = bs
        var fs = root.forwardStack.slice()
        fs.unshift(root.currentDir)
        root.forwardStack = fs
        root.currentDir = prev
        root.queryText = ""
        root.effectiveQuery = ""
        searchTimer.stop()
        if (prev === "")
            root.loadQuickWatch()
        else {
            root.loadFolder()
            root.loadDirs()
        }
    }

    function goForward() {
        if (root.forwardStack.length === 0)
            return
        var fs = root.forwardStack.slice()
        var next = fs.shift()
        root.forwardStack = fs
        var bs = root.backStack.slice()
        bs.push(root.currentDir)
        root.backStack = bs
        root.currentDir = next
        root.queryText = ""
        root.effectiveQuery = ""
        searchTimer.stop()
        if (next === "")
            root.loadQuickWatch()
        else {
            root.loadFolder()
            root.loadDirs()
        }
    }

    function goUp() {
        if (root.currentDir === "")
            return
        var parent = root.parentDir(root.currentDir)
        if (parent !== root.currentDir)
            root.openFolder(parent)
    }

    function navigateTo(path) {
        if (path === "")
            root.openQuickWatch()
        else
            root.openFolder(path)
    }

    // ---------------------------------------------------------------------
    // Actions
    // ---------------------------------------------------------------------
    function requestThumb(file) {
        if (!root.previewsOn || !file)
            return
        if (root.thumbUrls[file] || root.thumbPending[file] || root.thumbFailed[file])
            return
        var pendingMap = Object.assign({}, root.thumbPending)
        pendingMap[file] = true
        root.thumbPending = pendingMap
        root.req("thumb", { file: file }, function(data) {
            var pm = Object.assign({}, root.thumbPending)
            delete pm[file]
            root.thumbPending = pm
            if (data && data.path) {
                var u = Object.assign({}, root.thumbUrls)
                u[file] = root.fileUrl(data.path)
                root.thumbUrls = u
            } else {
                var f = Object.assign({}, root.thumbFailed)
                f[file] = true
                root.thumbFailed = f
            }
        })
    }

    function playFile(key) {
        if (!key)
            return
        root.flash("Playing…")
        root.req("play", { file: key }, function(data) {
            if (data && data.error)
                root.flash(data.error)
            else
                root.statusMessage = ""
            root.loadDirs()
            root.loadCurrent()
        })
    }

    function activateItem(item) {
        if (!item)
            return
        if (item.kind === "folder")
            root.openFolder(item.key)
        else
            root.playFile(item.key)
    }

    function afterAction(message) {
        if (message)
            root.flash(message)
        root.loadDirs()
        root.loadCurrent()
    }

    function togglePin(item) {
        if (!item || item.kind !== "folder")
            return
        root.req("toggle", { field: "pin", dir: item.key }, function(data) {
            if (data && data.error)
                root.flash(data.error)
            else
                root.afterAction(data.value ? "Pinned" : "Unpinned")
        })
    }

    function toggleFavorite(item) {
        if (!item || item.kind !== "folder")
            return
        root.req("toggle", { field: "favorite", dir: item.key }, function(data) {
            if (data && data.error)
                root.flash(data.error)
            else
                root.afterAction(data.value ? "Favorited" : "Removed favorite")
        })
    }

    function markFile(item, action) {
        if (!item || item.kind !== "file")
            return
        root.req(action, { file: item.key }, function(data) {
            if (data && data.error)
                root.flash(data.error)
            else
                root.afterAction(action === "done" ? "Marked finished" : "Marked not started")
        })
    }

    function setFolderSort(mode) {
        if (root.currentDir === "" || root.sortMode === mode)
            return
        root.req("set-sort", { dir: root.currentDir, mode: mode }, function(data) {
            if (data && data.error) {
                root.flash(data.error)
                return
            }
            root.sortMode = data.sort || mode
            root.loadFolder()
        })
    }

    function setConfigValue(key, value) {
        root.req("set-config", { key: key, value: String(value) }, function(data) {
            if (data && data.error) {
                root.flash(data.error)
                return
            }
            if (key === "show_missing")
                root.defaultShowMissing = (String(value) === "true")
            if (key === "folder_sort")
                root.defaultFolderSort = String(value)
            root.loadCurrent()
            root.flash("Saved setting")
        })
    }

    function backupNow() {
        root.req("backup", {}, function(data) {
            if (data && data.error)
                root.flash("Backup failed: " + data.error)
            else
                root.flash("Journal snapshot written")
        })
    }

    function rowContext(item) {
        if (!item)
            return null
        return {
            kind: item.kind,
            key: item.key,
            name: item.name,
            pinned: !!item.pinned,
            favorite: !!item.favorite,
            isQuick: !!item.isQuick
        }
    }

    function sidebarContext(d) {
        if (!d)
            return null
        return {
            kind: "folder",
            key: d.path,
            name: d.name,
            pinned: !!d.pinned,
            favorite: !!d.favorite,
            isQuick: true
        }
    }

    function openContext(item) {
        root.contextItem = item
        contextMenu.popup()
    }

    function openInfo(title, text) {
        root.infoTitle = title
        root.infoText = text
        infoDialog.open()
    }

    Component.onCompleted: {
        root.req("config", {}, function(data) {
            if (data && !data.error) {
                root.defaultShowMissing = !!data.show_missing
                root.showMissing = root.defaultShowMissing
                root.defaultFolderSort = data.folder_sort || "mtime"
            }
            root.req("dirs", {}, function(rd) {
                if (rd && !rd.error)
                    root.quickDirs = rd.folders || []
                if (initialDir && initialDir !== "")
                    root.openFolder(initialDir)
                else
                    root.loadQuickWatch()
            })
        })
    }

    // ---------------------------------------------------------------------
    // Timers / shortcuts
    // ---------------------------------------------------------------------
    Timer {
        id: searchTimer
        interval: 180
        repeat: false
        onTriggered: {
            root.effectiveQuery = root.queryText.trim()
            root.loadFolder()
        }
    }

    Timer {
        id: toastTimer
        interval: 3500
        repeat: false
        onTriggered: root.statusMessage = ""
    }

    Shortcut { sequence: "F5"; onActivated: root.refreshCurrent() }
    Shortcut { sequence: "F12"; onActivated: root.previewsOn = !root.previewsOn }
    Shortcut { sequence: "Ctrl+Q"; onActivated: Qt.quit() }
    Shortcut { sequence: "Ctrl+F"; onActivated: searchField.forceActiveFocus() }
    Shortcut { sequence: "Alt+Left"; onActivated: root.goBack() }
    Shortcut { sequence: "Alt+Right"; onActivated: root.goForward() }
    Shortcut { sequence: "Alt+Up"; onActivated: root.goUp() }

    // ---------------------------------------------------------------------
    // Toolbar
    // ---------------------------------------------------------------------
    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        Rectangle {
            Layout.fillWidth: true
            Layout.preferredHeight: 46
            color: theme.window

            Rectangle {
                anchors.bottom: parent.bottom
                width: parent.width
                height: 1
                color: theme.mid
                opacity: 0.45
            }

            RowLayout {
                anchors.fill: parent
                anchors.leftMargin: 8
                anchors.rightMargin: 8
                spacing: 4

                IconBtn { iconId: "back"; enabled: root.backStack.length > 0; onClicked: root.goBack(); ToolTip.visible: hovered; ToolTip.text: "Back (Alt+Left)" }
                IconBtn { iconId: "forward"; enabled: root.forwardStack.length > 0; onClicked: root.goForward(); ToolTip.visible: hovered; ToolTip.text: "Forward (Alt+Right)" }
                IconBtn { iconId: "up"; enabled: root.currentDir !== ""; onClicked: root.goUp(); ToolTip.visible: hovered; ToolTip.text: "Parent folder (Alt+Up)" }

                FlatBtn {
                    id: viewMenuButton
                    text: "▦ ▾"
                    onClicked: viewMenu.open()
                    ToolTip.visible: hovered
                    ToolTip.text: "View options"
                    Layout.preferredWidth: 52
                }

                Flickable {
                    Layout.fillWidth: true
                    Layout.preferredHeight: 32
                    contentWidth: crumbs.width
                    contentHeight: crumbs.height
                    clip: true
                    boundsBehavior: Flickable.StopAtBounds

                    Row {
                        id: crumbs
                        spacing: 0
                        Repeater {
                            model: root.breadcrumbs()
                            delegate: ToolButton {
                                id: crumbBtn
                                flat: true
                                implicitHeight: 32
                                text: modelData.name
                                font.pixelSize: 13
                                background: Rectangle {
                                    radius: 4
                                    color: crumbBtn.hovered ? theme.hover : "transparent"
                                }
                                contentItem: Text {
                                    text: crumbBtn.text
                                    color: theme.windowText
                                    font.pixelSize: 13
                                    verticalAlignment: Text.AlignVCenter
                                    elide: Text.ElideRight
                                    leftPadding: 8
                                    rightPadding: 8
                                }
                                onClicked: root.navigateTo(modelData.path)
                            }
                        }
                    }
                }

                TextField {
                    id: searchField
                    Layout.preferredWidth: 260
                    implicitHeight: 32
                    enabled: root.currentDir !== ""
                    placeholderText: root.currentDir === "" ? "Quick Watch" : "Search in folder…"
                    text: root.queryText
                    color: theme.text
                    placeholderTextColor: theme.placeholderText
                    selectByMouse: true
                    font.pixelSize: 13
                    leftPadding: 10
                    rightPadding: 30
                    background: Rectangle {
                        radius: 6
                        color: theme.base
                        border.width: 1
                        border.color: searchField.activeFocus ? theme.highlight : theme.mid
                    }
                    onTextEdited: function(newText) {
                        root.queryText = newText
                        searchTimer.restart()
                    }
                    Keys.onEscapePressed: function(event) {
                        root.queryText = ""
                        root.effectiveQuery = ""
                        searchTimer.stop()
                        root.loadFolder()
                    }
                }

                FlatBtn {
                    visible: root.queryText !== ""
                    text: "✕"
                    Layout.preferredWidth: 32
                    leftPadding: 0
                    rightPadding: 0
                    onClicked: {
                        root.queryText = ""
                        root.effectiveQuery = ""
                        searchTimer.stop()
                        root.loadFolder()
                        searchField.forceActiveFocus()
                    }
                }

                BusyIndicator {
                    running: root.loadingFolder
                    visible: root.loadingFolder
                    implicitWidth: 22
                    implicitHeight: 22
                    Layout.preferredWidth: 22
                    Layout.preferredHeight: 22
                }

                FlatBtn {
                    id: settingsMenuButton
                    text: "☰"
                    Layout.preferredWidth: 40
                    onClicked: settingsMenu.open()
                    ToolTip.visible: hovered
                    ToolTip.text: "Settings"
                }
            }
        }

        // -----------------------------------------------------------------
        // Sidebar + main area
        // -----------------------------------------------------------------
        RowLayout {
            Layout.fillWidth: true
            Layout.fillHeight: true
            spacing: 0

            // Places sidebar
            Rectangle {
                Layout.preferredWidth: 232
                Layout.fillHeight: true
                color: theme.window

                Rectangle {
                    anchors.right: parent.right
                    width: 1
                    height: parent.height
                    color: theme.mid
                    opacity: 0.4
                }

                ColumnLayout {
                    anchors.fill: parent
                    spacing: 0

                    // Quick Watch home
                    Rectangle {
                        id: homeItem
                        Layout.fillWidth: true
                        Layout.preferredHeight: 38
                        color: root.currentDir === "" ? theme.selected : (homeHover.hovered ? theme.hover : "transparent")
                        HoverHandler { id: homeHover }
                        RowLayout {
                            anchors.fill: parent
                            anchors.leftMargin: 10
                            anchors.rightMargin: 8
                            spacing: 8
                            Image {
                                source: "image://icons/home"
                                sourceSize.width: 18
                                sourceSize.height: 18
                                Layout.preferredWidth: 18
                                Layout.preferredHeight: 18
                                fillMode: Image.PreserveAspectFit
                            }
                            Text {
                                text: "Quick Watch"
                                color: root.currentDir === "" ? theme.selectedText : theme.windowText
                                font.pixelSize: 13
                                font.weight: Font.Medium
                                Layout.fillWidth: true
                                elide: Text.ElideRight
                                verticalAlignment: Text.AlignVCenter
                            }
                        }
                        MouseArea {
                            anchors.fill: parent
                            onClicked: root.openQuickWatch()
                        }
                    }

                    ScrollView {
                        Layout.fillWidth: true
                        Layout.fillHeight: true
                        clip: true
                        contentWidth: availableWidth
                        contentHeight: sidebarColumn.implicitHeight

                        Column {
                            id: sidebarColumn
                            width: parent.width
                            spacing: 0

                            Repeater {
                                model: root.sidebarEntries()
                                delegate: Item {
                                    id: sideEntry
                                    property var entry: modelData
                                    width: sidebarColumn.width
                                    height: entry.header ? 28 : 34

                                    // Section header
                                    Text {
                                        visible: sideEntry.entry.header
                                        anchors.left: parent.left
                                        anchors.leftMargin: 12
                                        anchors.bottom: parent.bottom
                                        anchors.bottomMargin: 4
                                        text: sideEntry.entry.header ? sideEntry.entry.title.toUpperCase() : ""
                                        color: theme.placeholderText
                                        font.pixelSize: 10
                                        font.letterSpacing: 0.8
                                    }

                                    // Folder entry
                                    Rectangle {
                                        visible: !sideEntry.entry.header
                                        anchors.fill: parent
                                        color: !sideEntry.entry.header && root.currentDir === sideEntry.entry.dir.path
                                               ? theme.selected
                                               : (sideHover.hovered ? theme.hover : "transparent")
                                        HoverHandler { id: sideHover; enabled: !sideEntry.entry.header }
                                        RowLayout {
                                            anchors.fill: parent
                                            anchors.leftMargin: 16
                                            anchors.rightMargin: 8
                                            spacing: 8
                                            visible: !sideEntry.entry.header
                                            Image {
                                                source: "image://icons/folder"
                                                sourceSize.width: 16
                                                sourceSize.height: 16
                                                Layout.preferredWidth: 16
                                                Layout.preferredHeight: 16
                                                fillMode: Image.PreserveAspectFit
                                            }
                                            Text {
                                                text: sideEntry.entry.header ? "" : sideEntry.entry.dir.name
                                                color: (!sideEntry.entry.header && root.currentDir === sideEntry.entry.dir.path) ? theme.selectedText : theme.windowText
                                                font.pixelSize: 13
                                                Layout.fillWidth: true
                                                elide: Text.ElideRight
                                                verticalAlignment: Text.AlignVCenter
                                            }
                                            Text {
                                                visible: !sideEntry.entry.header && (sideEntry.entry.dir.pinned || sideEntry.entry.dir.favorite)
                                                text: sideEntry.entry.header ? "" : ((sideEntry.entry.dir.pinned ? "📌 " : "") + (sideEntry.entry.dir.favorite ? "★" : ""))
                                                color: (!sideEntry.entry.header && root.currentDir === sideEntry.entry.dir.path) ? theme.selectedText : theme.placeholderText
                                                font.pixelSize: 11
                                            }
                                        }
                                        MouseArea {
                                            anchors.fill: parent
                                            acceptedButtons: Qt.LeftButton | Qt.RightButton
                                            onClicked: function(mouse) {
                                                if (sideEntry.entry.header)
                                                    return
                                                if (mouse.button === Qt.RightButton)
                                                    root.openContext(root.sidebarContext(sideEntry.entry.dir))
                                                else
                                                    root.openFolder(sideEntry.entry.dir.path)
                                            }
                                        }
                                    }
                                }
                            }

                            Text {
                                visible: root.quickDirs.length === 0
                                width: parent.width - 24
                                anchors.horizontalCenter: parent.horizontalCenter
                                topPadding: 12
                                text: "No watched folders yet.\nPlay something in mpv or pin a folder with wj pin <dir>."
                                color: theme.placeholderText
                                font.pixelSize: 12
                                wrapMode: Text.Wrap
                                horizontalAlignment: Text.AlignHCenter
                            }
                        }
                    }
                }
            }

            // Main content area
            Rectangle {
                Layout.fillWidth: true
                Layout.fillHeight: true
                color: theme.base
                clip: true

                // Empty state
                Text {
                    anchors.centerIn: parent
                    width: Math.min(parent.width - 80, 520)
                    visible: root.rows.length === 0 && !root.loadingFolder
                    horizontalAlignment: Text.AlignHCenter
                    wrapMode: Text.Wrap
                    color: theme.placeholderText
                    font.pixelSize: 14
                    text: {
                        if (root.currentDir === "")
                            return "No watched folders yet — play something in mpv or pin a folder with wj pin <dir>"
                        if (root.effectiveQuery !== "")
                            return "No matches for “" + root.effectiveQuery + "”"
                        return "This folder is empty"
                    }
                }

                // Icons / grid view
                GridView {
                    id: grid
                    anchors.fill: parent
                    anchors.margins: 6
                    visible: root.viewMode === "icons"
                    clip: true
                    focus: true
                    model: root.rows
                    cellWidth: root.tileW + 24
                    cellHeight: Math.round(root.tileW * 9 / 16) + 98
                    boundsBehavior: Flickable.StopAtBounds
                    ScrollBar.vertical: ScrollBar { }
                    onModelChanged: currentIndex = root.rows.length > 0 ? 0 : -1
                    Keys.onReturnPressed: {
                        if (currentIndex >= 0 && currentIndex < root.rows.length)
                            root.activateItem(root.rows[currentIndex])
                    }
                    Keys.onEnterPressed: {
                        if (currentIndex >= 0 && currentIndex < root.rows.length)
                            root.activateItem(root.rows[currentIndex])
                    }

                    delegate: Item {
                        id: tile
                        property var item: modelData
                        width: grid.cellWidth
                        height: grid.cellHeight

                        HoverHandler { id: tileHover }

                        Rectangle {
                            anchors.fill: parent
                            anchors.margins: 5
                            radius: 6
                            color: grid.currentIndex === index ? theme.selected
                                   : (tileHover.hovered ? theme.hover : "transparent")
                        }

                        MouseArea {
                            anchors.fill: parent
                            acceptedButtons: Qt.LeftButton | Qt.RightButton
                            onClicked: function(mouse) {
                                grid.forceActiveFocus()
                                grid.currentIndex = index
                                if (mouse.button === Qt.RightButton)
                                    root.openContext(root.rowContext(tile.item))
                            }
                            onDoubleClicked: function(mouse) {
                                if (mouse.button === Qt.LeftButton)
                                    root.activateItem(tile.item)
                            }
                        }

                        Column {
                            anchors.fill: parent
                            anchors.margins: 12
                            spacing: 5

                            Item {
                                width: parent.width
                                height: Math.round(width * 9 / 16)

                                Rectangle {
                                    anchors.fill: parent
                                    visible: tile.item.kind === "file"
                                    color: "transparent"
                                    border.width: 1
                                    border.color: theme.mid
                                    opacity: 0.8
                                    radius: 4
                                }

                                Image {
                                    id: thumbImage
                                    anchors.fill: parent
                                    anchors.margins: 1
                                    source: (root.previewsOn && tile.item.thumb) ? (root.thumbUrls[tile.item.thumb] || "") : ""
                                    fillMode: Image.PreserveAspectCrop
                                    asynchronous: true
                                    cache: true
                                    visible: status === Image.Ready
                                    clip: true
                                }

                                // Folder icon (Dolphin-style)
                                Image {
                                    visible: tile.item.kind === "folder"
                                    anchors.centerIn: parent
                                    width: Math.min(parent.height * 0.85, parent.width * 0.5)
                                    height: width
                                    source: "image://icons/folder"
                                    sourceSize.width: 128
                                    sourceSize.height: 128
                                    fillMode: Image.PreserveAspectFit
                                    smooth: true
                                }

                                // File placeholder icon
                                Image {
                                    visible: tile.item.kind !== "folder" && (!root.previewsOn || !tile.item.thumb || root.thumbFailed[tile.item.thumb] || !root.thumbUrls[tile.item.thumb])
                                    anchors.centerIn: parent
                                    width: Math.min(parent.height * 0.5, parent.width * 0.32)
                                    height: width
                                    source: "image://icons/video"
                                    sourceSize.width: 96
                                    sourceSize.height: 96
                                    fillMode: Image.PreserveAspectFit
                                    opacity: 0.7
                                }

                                Text {
                                    visible: tile.item.kind !== "folder" && root.previewsOn && !!tile.item.thumb
                                             && !!root.thumbPending[tile.item.thumb] && !root.thumbUrls[tile.item.thumb] && !root.thumbFailed[tile.item.thumb]
                                    anchors.horizontalCenter: parent.horizontalCenter
                                    anchors.bottom: parent.bottom
                                    anchors.bottomMargin: 8
                                    text: "loading…"
                                    color: theme.placeholderText
                                    font.pixelSize: 11
                                }
                            }

                            Text {
                                width: parent.width
                                horizontalAlignment: Text.AlignHCenter
                                text: root.highlightHtml(root.displayName(tile.item), tile.item.name_hits || [], grid.currentIndex === index)
                                textFormat: Text.StyledText
                                color: grid.currentIndex === index ? theme.selectedText : theme.text
                                font.pixelSize: 13
                                font.weight: Font.Medium
                                maximumLineCount: 2
                                wrapMode: Text.Wrap
                                elide: Text.ElideMiddle
                            }

                            Text {
                                width: parent.width
                                horizontalAlignment: Text.AlignHCenter
                                visible: root.displayStatus(tile.item) !== "" && (!!tile.item.isQuick || tile.item.kind !== "folder")
                                text: root.displayStatus(tile.item)
                                color: grid.currentIndex === index ? theme.selectedText : root.statusColor(tile.item)
                                font.pixelSize: 11
                                elide: Text.ElideRight
                            }

                            Text {
                                width: parent.width
                                horizontalAlignment: Text.AlignHCenter
                                visible: text !== ""
                                text: root.highlightHtml(tile.item.rel_dir || "", tile.item.rel_hits || [], grid.currentIndex === index)
                                textFormat: Text.StyledText
                                color: grid.currentIndex === index ? theme.selectedText : theme.placeholderText
                                font.pixelSize: 11
                                elide: Text.ElideMiddle
                                maximumLineCount: 1
                            }
                        }

                        onItemChanged: root.requestThumb(tile.item.thumb)
                        Component.onCompleted: root.requestThumb(tile.item.thumb)

                        Connections {
                            target: root
                            function onPreviewsOnChanged() {
                                if (root.previewsOn)
                                    root.requestThumb(tile.item.thumb)
                            }
                        }
                    }
                }

                // Details / list view
                Item {
                    anchors.fill: parent
                    visible: root.viewMode === "details"

                    Rectangle {
                        id: headerRow
                        anchors.top: parent.top
                        anchors.left: parent.left
                        anchors.right: parent.right
                        height: 32
                        color: theme.window
                        RowLayout {
                            anchors.fill: parent
                            anchors.leftMargin: 12
                            anchors.rightMargin: 14
                            spacing: 12
                            Item { Layout.preferredWidth: 74; Layout.preferredHeight: 1 }
                            Text { text: "Name"; color: theme.placeholderText; font.pixelSize: 11; Layout.fillWidth: true }
                            Text { text: "Status"; color: theme.placeholderText; font.pixelSize: 11; Layout.preferredWidth: 150; elide: Text.ElideRight }
                            Text { text: "Subfolder"; color: theme.placeholderText; font.pixelSize: 11; Layout.preferredWidth: 170; elide: Text.ElideRight }
                            Text { text: "Last played"; color: theme.placeholderText; font.pixelSize: 11; Layout.preferredWidth: 90; elide: Text.ElideRight }
                        }
                        Rectangle { anchors.bottom: parent.bottom; width: parent.width; height: 1; color: theme.mid; opacity: 0.4 }
                    }

                    ListView {
                        id: detailsList
                        anchors.top: headerRow.bottom
                        anchors.left: parent.left
                        anchors.right: parent.right
                        anchors.bottom: parent.bottom
                        clip: true
                        focus: true
                        model: root.rows
                        boundsBehavior: Flickable.StopAtBounds
                        ScrollBar.vertical: ScrollBar { }
                        onModelChanged: currentIndex = root.rows.length > 0 ? 0 : -1
                        Keys.onReturnPressed: {
                            if (currentIndex >= 0 && currentIndex < root.rows.length)
                                root.activateItem(root.rows[currentIndex])
                        }
                        Keys.onEnterPressed: {
                            if (currentIndex >= 0 && currentIndex < root.rows.length)
                                root.activateItem(root.rows[currentIndex])
                        }

                        delegate: Rectangle {
                            id: detRow
                            property var item: modelData
                            width: detailsList.width
                            height: 38
                            color: detailsList.currentIndex === index ? theme.selected
                                   : (detHover.hovered ? theme.hover : (index % 2 === 1 ? theme.rowAlt : "transparent"))

                            HoverHandler { id: detHover }

                            MouseArea {
                                anchors.fill: parent
                                acceptedButtons: Qt.LeftButton | Qt.RightButton
                                onClicked: function(mouse) {
                                    detailsList.forceActiveFocus()
                                    detailsList.currentIndex = index
                                    if (mouse.button === Qt.RightButton)
                                        root.openContext(root.rowContext(detRow.item))
                                }
                                onDoubleClicked: function(mouse) {
                                    if (mouse.button === Qt.LeftButton)
                                        root.activateItem(detRow.item)
                                }
                            }

                            RowLayout {
                                anchors.fill: parent
                                anchors.leftMargin: 12
                                anchors.rightMargin: 14
                                spacing: 12

                                Item {
                                    Layout.preferredWidth: 74
                                    Layout.preferredHeight: 32
                                    Rectangle {
                                        anchors.centerIn: parent
                                        width: 58
                                        height: 32
                                        radius: 3
                                        color: "transparent"
                                        border.width: 1
                                        border.color: theme.mid
                                        opacity: 0.6
                                        visible: detRow.item.kind === "file"
                                    }
                                    Image {
                                        anchors.centerIn: parent
                                        width: 56
                                        height: 30
                                        source: (root.previewsOn && detRow.item.thumb) ? (root.thumbUrls[detRow.item.thumb] || "") : ""
                                        fillMode: Image.PreserveAspectCrop
                                        asynchronous: true
                                        cache: true
                                        visible: detRow.item.kind === "file" && status === Image.Ready
                                        clip: true
                                    }
                                    Image {
                                        visible: detRow.item.kind === "folder"
                                        anchors.centerIn: parent
                                        width: 22
                                        height: 22
                                        source: "image://icons/folder"
                                        sourceSize.width: 48
                                        sourceSize.height: 48
                                        fillMode: Image.PreserveAspectFit
                                    }
                                    Image {
                                        visible: detRow.item.kind === "file" && (!root.previewsOn || !detRow.item.thumb || !root.thumbUrls[detRow.item.thumb])
                                        anchors.centerIn: parent
                                        width: 16
                                        height: 16
                                        source: "image://icons/video"
                                        sourceSize.width: 32
                                        sourceSize.height: 32
                                        fillMode: Image.PreserveAspectFit
                                        opacity: 0.6
                                    }
                                }

                                Text {
                                    Layout.fillWidth: true
                                    text: root.highlightHtml(root.displayName(detRow.item), detRow.item.name_hits || [], detailsList.currentIndex === index)
                                    textFormat: Text.StyledText
                                    color: detailsList.currentIndex === index ? theme.selectedText : theme.text
                                    font.pixelSize: 13
                                    elide: Text.ElideMiddle
                                    verticalAlignment: Text.AlignVCenter
                                }
                                Text {
                                    Layout.preferredWidth: 150
                                    text: root.displayStatus(detRow.item)
                                    color: detailsList.currentIndex === index ? theme.selectedText : root.statusColor(detRow.item)
                                    font.pixelSize: 12
                                    elide: Text.ElideRight
                                    verticalAlignment: Text.AlignVCenter
                                }
                                Text {
                                    Layout.preferredWidth: 170
                                    text: root.highlightHtml(detRow.item.rel_dir || "", detRow.item.rel_hits || [], detailsList.currentIndex === index)
                                    textFormat: Text.StyledText
                                    color: detailsList.currentIndex === index ? theme.selectedText : theme.placeholderText
                                    font.pixelSize: 12
                                    elide: Text.ElideMiddle
                                    verticalAlignment: Text.AlignVCenter
                                }
                                Text {
                                    Layout.preferredWidth: 90
                                    text: detRow.item.when || ""
                                    color: detailsList.currentIndex === index ? theme.selectedText : theme.placeholderText
                                    font.pixelSize: 12
                                    elide: Text.ElideRight
                                    verticalAlignment: Text.AlignVCenter
                                }
                            }
                        }
                    }
                }

                // Toast / status message
                Rectangle {
                    visible: root.statusMessage !== ""
                    anchors.horizontalCenter: parent.horizontalCenter
                    anchors.bottom: parent.bottom
                    anchors.bottomMargin: 18
                    width: toastText.implicitWidth + 28
                    height: 34
                    radius: 8
                    color: theme.window
                    border.width: 1
                    border.color: theme.mid
                    z: 10
                    Text {
                        id: toastText
                        anchors.centerIn: parent
                        text: root.statusMessage
                        color: theme.windowText
                        font.pixelSize: 12
                    }
                }
            }
        }
    }

    // ---------------------------------------------------------------------
    // View options menu (left of search bar)
    // ---------------------------------------------------------------------
    Menu {
        id: viewMenu
        width: 270
        MenuItem {
            text: "Icons"
            checkable: true
            checked: root.viewMode === "icons"
            onTriggered: root.viewMode = "icons"
        }
        MenuItem {
            text: "Details"
            checkable: true
            checked: root.viewMode === "details"
            onTriggered: root.viewMode = "details"
        }
        MenuSeparator { }
        MenuItem {
            text: "Zoom In"
            enabled: root.zoomStep < root.zoomWidths.length - 1
            onTriggered: root.zoomStep = Math.min(root.zoomWidths.length - 1, root.zoomStep + 1)
        }
        MenuItem {
            text: "Zoom Out"
            enabled: root.zoomStep > 0
            onTriggered: root.zoomStep = Math.max(0, root.zoomStep - 1)
        }
        Menu {
            title: "Sort By"
            enabled: root.currentDir !== ""
            MenuItem {
                text: "Modified time (newest first)"
                checkable: true
                checked: root.sortMode === "mtime"
                onTriggered: root.setFolderSort("mtime")
            }
            MenuItem {
                text: "Numeric (S01E01, S01E02, …)"
                checkable: true
                checked: root.sortMode === "numeric"
                onTriggered: root.setFolderSort("numeric")
            }
        }
        MenuSeparator { }
        MenuItem {
            text: "Show Previews\tF12"
            checkable: true
            checked: root.previewsOn
            onTriggered: root.previewsOn = !root.previewsOn
        }
        MenuItem {
            text: "Show Folders"
            enabled: root.currentDir !== ""
            checkable: true
            checked: root.showFolders
            onTriggered: {
                root.showFolders = !root.showFolders
                root.loadCurrent()
            }
        }
        MenuItem {
            text: "Show Missing Files"
            enabled: root.currentDir !== ""
            checkable: true
            checked: root.showMissing
            onTriggered: {
                root.showMissing = !root.showMissing
                root.loadCurrent()
            }
        }
        MenuSeparator { }
        MenuItem {
            text: "Refresh\tF5"
            onTriggered: root.refreshCurrent()
        }
    }

    // ---------------------------------------------------------------------
    // Settings menu (right)
    // ---------------------------------------------------------------------
    Menu {
        id: settingsMenu
        width: 280
        MenuItem {
            text: "Show missing files by default"
            checkable: true
            checked: root.defaultShowMissing
            onTriggered: root.setConfigValue("show_missing", !root.defaultShowMissing)
        }
        Menu {
            title: "Default folder sort"
            MenuItem {
                text: "Modified time (newest first)"
                checkable: true
                checked: root.defaultFolderSort === "mtime"
                onTriggered: root.setConfigValue("folder_sort", "mtime")
            }
            MenuItem {
                text: "Numeric (S01E01, S01E02, …)"
                checkable: true
                checked: root.defaultFolderSort === "numeric"
                onTriggered: root.setConfigValue("folder_sort", "numeric")
            }
        }
        MenuSeparator { }
        MenuItem {
            text: "Backup journal now"
            onTriggered: root.backupNow()
        }
        MenuItem {
            text: "Refresh\tF5"
            onTriggered: root.refreshCurrent()
        }
        MenuItem {
            text: "Open config.toml"
            onTriggered: Qt.openUrlExternally("file://" + configPath)
        }
        MenuSeparator { }
        MenuItem {
            text: "Keyboard shortcuts"
            onTriggered: root.openInfo("Keyboard shortcuts",
                "F5 — Refresh\nF12 — Toggle previews\nCtrl+F — Focus search\nAlt+← / Alt+→ — Back / Forward\nAlt+↑ — Parent folder\nCtrl+Q — Quit\n\nDouble-click: play file / open folder\nRight-click: play, pin, favorite, mark status")
        }
        MenuItem {
            text: "About wj-qt"
            onTriggered: root.openInfo("wj-qt",
                "Qt Quick browser for the wj watch journal.\n\nPlayback uses external mpv; the watch-journal.lua script keeps recording progress. CLI and terminal TUI remain available via wj.")
        }
        MenuSeparator { }
        MenuItem {
            text: "Quit\tCtrl+Q"
            onTriggered: Qt.quit()
        }
    }

    // ---------------------------------------------------------------------
    // Context menu
    // ---------------------------------------------------------------------
    Menu {
        id: contextMenu
        width: 220

        MenuItem {
            text: "Play"
            visible: root.contextItem !== null && root.contextItem.kind === "file"
            onTriggered: root.playFile(root.contextItem.key)
        }
        MenuItem {
            text: "Open"
            visible: root.contextItem !== null && root.contextItem.kind === "folder"
            onTriggered: root.openFolder(root.contextItem.key)
        }
        MenuSeparator {
            visible: root.contextItem !== null
        }
        MenuItem {
            text: root.contextItem !== null && root.contextItem.pinned ? "Unpin" : "Pin"
            visible: root.contextItem !== null && root.contextItem.kind === "folder"
            onTriggered: root.togglePin(root.contextItem)
        }
        MenuItem {
            text: root.contextItem !== null && root.contextItem.favorite ? "Remove favorite" : "Favorite"
            visible: root.contextItem !== null && root.contextItem.kind === "folder"
            onTriggered: root.toggleFavorite(root.contextItem)
        }
        MenuSeparator {
            visible: root.contextItem !== null && root.contextItem.kind === "file"
        }
        MenuItem {
            text: "Mark finished"
            visible: root.contextItem !== null && root.contextItem.kind === "file"
            onTriggered: root.markFile(root.contextItem, "done")
        }
        MenuItem {
            text: "Mark not started"
            visible: root.contextItem !== null && root.contextItem.kind === "file"
            onTriggered: root.markFile(root.contextItem, "undo")
        }
    }

    // ---------------------------------------------------------------------
    // Info dialog
    // ---------------------------------------------------------------------
    Dialog {
        id: infoDialog
        title: root.infoTitle
        modal: true
        standardButtons: Dialog.Ok
        anchors.centerIn: Overlay.overlay
        width: 480
        contentItem: Text {
            text: root.infoText
            color: theme.text
            font.pixelSize: 13
            wrapMode: Text.Wrap
            lineHeight: 1.25
        }
        background: Rectangle {
            radius: 8
            color: theme.window
            border.width: 1
            border.color: theme.mid
        }
    }
}
