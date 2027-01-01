Dialog {
    closeOnQ: true
    maxWidthPercent: 80
    maxHeightPercent: 80
    title: App.isProduct ? qsTrId("autodoc.dialog.mismatch.connecting_to_autodoc") : qsTrId("autodoc.dialog.mismatch.backend_version_mismatch")
    width: 72
    dim: true
    Text { wrapMode: Tui.WordWrap; text: App.mismatchQuestion }
    DialogButtonBox {
        Button { text: App.isProduct ? qsTrId("autodoc.dialog.mismatch.not_now") : qsTrId("autodoc.dialog.mismatch.quit"); DialogButtonBox.buttonRole: DialogButtonBox.RejectRole }
        Button { text: qsTrId("autodoc.dialog.mismatch.retry"); visible: App.isProduct; DialogButtonBox.buttonRole: DialogButtonBox.ActionRole; onClicked: App.retryMismatch() }
        Button { text: qsTrId("autodoc.dialog.mismatch.restart_now"); visible: App.canRestartMismatch; DialogButtonBox.buttonRole: DialogButtonBox.ActionRole; onClicked: App.restartMismatch() }
    }
    onRejected: App.quitMismatch()
}
