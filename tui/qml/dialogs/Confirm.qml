// Confirm.qml — the one yes-or-no question a feature asks (Core.Ask, ask.go) before it does what it
// cannot undo. No comes first, so Enter alone does nothing; y and n answer by their mnemonics. A third
// button, when the question has one, answers neither (Question.Other). A question whose Yes loses
// nothing has Yes first (Question.YesFirst).
Dialog {
    closeOnQ: true
    maxWidthPercent: 80
    maxHeightPercent: 80
    title: App.askTitle
    width: 64
    dim: false
    onAccepted: App.askAccepted()
    onRejected: App.askRejected()
    onClosed: App.askClosed()
    Text { wrapMode: Tui.WordWrap; text: App.askText }
    DialogButtonBox {
        Button { text: App.askYesTop; visible: App.askYesFirst; enabled: App.askYesFirst; DialogButtonBox.buttonRole: DialogButtonBox.AcceptRole }
        Button { text: App.askNo; DialogButtonBox.buttonRole: DialogButtonBox.RejectRole }
        Button { text: App.askOther; visible: App.askOtherShown; enabled: App.askOtherShown; DialogButtonBox.buttonRole: DialogButtonBox.DestructiveRole; onClicked: App.askOtherChosen() }
        Button { text: App.askYes; visible: App.askYesLast; enabled: App.askYesLast; DialogButtonBox.buttonRole: DialogButtonBox.AcceptRole }
    }
}
