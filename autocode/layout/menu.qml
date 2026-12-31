        // the project: which folder the window is on, its tree, and the KB beside it (AutoCode's)
        Menu {
            title: qsTrId("autocode.menu.project")
            MenuItem { text: qsTrId("autocode.menu.open"); onTriggered: App.openProject() }
            MenuItem { text: qsTrId("autocode.menu.tree"); onTriggered: App.toggleProjectTree() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autocode.menu.kb"); onTriggered: App.pickWorkspace() }
        }
