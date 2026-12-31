// SessionRename.qml — a session's name, from the list of sessions; Enter keeps it (sessionlist.go).
Dialog {
    closeOnQ: false
    maxWidthPercent: 80
    title: qsTrId("autodoc.dialog.sessionRename.title")
    width: 64
    dim: false
    Flex {
        direction: Tui.Vertical
        Text { text: qsTrId("autodoc.dialog.sessionRename.name") }
        TextField { id: sessionRenameField; text: App.sessionRenameText; onAccepted: App.sessionNamed(text) }
    }
}
