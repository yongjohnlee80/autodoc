// Sessions.qml — Go › Sessions…, and the question as AutoDoc starts: the live sessions, then those that are over, with what happened in
// the one under the cursor (sessionlist.go). Enter opens a live one in this window's place.
Dialog {
    closeOnQ: true
    onClosed: App.sessionsClosed()
    maxWidthPercent: 90
    maxHeightPercent: 80
    title: App.sessionsTitle
    width: 96
    dim: false
    Flex {
        direction: Tui.Vertical
        TableView {
            id: sessionTable
            palette.highlight: Theme.document.highlight
            palette.highlightedText: Theme.document.highlightedText
            model: App.sessions
            Layout.fillHeight: true
            onActivated: App.sessionOpen(index)
            onCurrentIndexChanged: App.sessionShown(index)
            TableViewColumn { role: "name"; title: "SESSION"; width: 0 }
            TableViewColumn { role: "workspace"; title: "WORKSPACE"; width: 18 }
            TableViewColumn { role: "state"; title: "STATE"; width: 14 }
            TableViewColumn { role: "last"; title: "LAST WINDOW"; width: 17 }
        }
        Text { text: App.sessionsDetail; wrapMode: Tui.WordWrap }
        Text { text: App.sessionsStatus; wrapMode: Tui.WordWrap }
    }
    DialogButtonBox {
        Button { text: qsTrId("autodoc.dialog.sessions.open"); DialogButtonBox.buttonRole: DialogButtonBox.ActionRole; onClicked: App.sessionOpen(sessionTable.currentIndex) }
        Button { text: qsTrId("autodoc.dialog.sessions.rename"); DialogButtonBox.buttonRole: DialogButtonBox.ActionRole; onClicked: App.sessionRename(sessionTable.currentIndex) }
        Button { text: qsTrId("autodoc.dialog.sessions.end"); DialogButtonBox.buttonRole: DialogButtonBox.ActionRole; onClicked: App.sessionEnd(sessionTable.currentIndex) }
        Button { text: qsTrId("autodoc.dialog.sessions.close_q"); DialogButtonBox.buttonRole: DialogButtonBox.RejectRole }
    }
}
