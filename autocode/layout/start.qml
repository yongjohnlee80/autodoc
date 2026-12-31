    // the start page, and Project › Open…: the projects opened before, or a folder typed (AutoCode's)
    Picker {
        id: projectPick
        name: "project"
        title: qsTrId("autocode.start.title")
        label: qsTrId("autocode.start.label")
        fieldText: App.projectField
        model: App.projectRows
        listTitle: qsTrId("autocode.start.recent")
        previewTitle: App.projectPreviewTitle
        previewText: App.projectPreviewText
        previewAt: App.projectPreviewAt
        acceptText: qsTrId("autocode.start.accept")
        TableViewColumn { role: "name"; title: "PROJECT"; width: 24 }
        TableViewColumn { role: "folder"; title: "FOLDER"; width: 0; elideMode: Tui.ElidePath }
    }
