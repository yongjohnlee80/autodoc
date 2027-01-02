    // the start page, and File › Open project…: the projects opened before, a folder typed, or one looked for
    // (AutoCode's)
    Picker {
        id: projectPick
        name: "project"
        title: App.projectTitle
        label: qsTrId("autocode.start.label")
        fieldText: App.projectField
        note: App.projectNote
        noteShown: true
        model: App.projectRows
        listTitle: qsTrId("autocode.start.recent")
        previewTitle: App.projectPreviewTitle
        previewText: App.projectPreviewText
        previewAt: App.projectPreviewAt
        acceptText: qsTrId("autocode.start.accept")
        TableViewColumn { role: "name"; title: "PROJECT"; width: 24 }
        TableViewColumn { role: "folder"; title: "FOLDER"; width: 0; elideMode: Tui.ElidePath }
        footer: Flex {
            direction: Tui.Horizontal
            Button { text: qsTrId("autocode.start.browse"); onClicked: App.browseProject() }
            Text { text: "  " }
            Button { text: qsTrId("autocode.start.new"); onClicked: App.newProject() }
        }
    }
    FolderDialog {
        id: projectFolder
        title: qsTrId("autocode.start.folder_how")
        currentFolder: App.projectFolder
        dim: false
        onAccepted: App.projectFolderChosen(selectedFolder)
    }
    // File › New project…
    Dialog {
        id: projectNew
        closeOnQ: false
        maxWidthPercent: 80
        width: 76
        title: qsTrId("autocode.new.title")
        dim: false
        Flex {
            direction: Tui.Vertical
            Text { text: qsTrId("autocode.new.name") }
            TextField { id: projectName; text: App.projectNewName; placeholderText: "greeter"; onTextEdited: App.projectNewNamed(text); onAccepted: App.createProject() }
            Text { text: qsTrId("autocode.new.place") }
            Flex {
                direction: Tui.Horizontal
                TextField { id: projectPlaceField; Layout.fillWidth: true; text: App.projectNewPlace; onTextEdited: App.projectNewPlaced(text); onAccepted: App.createProject() }
                Text { text: "  " }
                Button { text: qsTrId("autocode.start.browse"); onClicked: App.browseProjectPlace() }
            }
            Text { text: App.projectNewPath; color: Theme.document.lineNumber; wrapMode: Tui.WordWrap }
            CheckBox { text: qsTrId("autocode.new.git"); visible: App.projectGitThere; checked: App.projectNewGit; onToggled: App.toggleProjectNewGit() }
            Text { text: App.projectNewNote; color: Theme.syntax.alert; wrapMode: Tui.WordWrap }
        }
        DialogButtonBox {
            Button { text: qsTrId("autocode.new.create"); DialogButtonBox.buttonRole: DialogButtonBox.AcceptRole }
            Button { text: qsTrId("autocode.new.cancel"); DialogButtonBox.buttonRole: DialogButtonBox.RejectRole }
        }
        onAccepted: App.createProject()
    }
    FolderDialog {
        id: projectPlace
        title: qsTrId("autocode.start.folder_how")
        currentFolder: App.projectFolder
        dim: false
        onAccepted: App.projectPlaceChosen(selectedFolder)
    }
