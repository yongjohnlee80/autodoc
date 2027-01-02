        // the project's tree: its folder, as the disk has it (AutoCode's)
        Panel {
            id: project
            TileManager.edge: "left"; TileManager.edges: "left right"
            TileManager.size: 24
            TileManager.minimumWidth: 25; TileManager.minimumHeight: 4
            TileManager.tiled: true
            heading: qsTrId("autocode.tree.heading")
            closeOnQ: true
            edge: "left"
            size: 24
            length: 100
            minimumSize: 15
            maximizable: true
            onOpened: App.panelOpened("project")
            onClosed: App.panelClosed("project")
            onChanged: App.panelChanged("project", operation, maximized)
            Flex {
                direction: Tui.Vertical
                // with no project open, the ways into one
                Text { text: qsTrId("autocode.tree.none"); wrapMode: Tui.WordWrap; visible: App.projectNone }
                Button { text: qsTrId("autocode.menu.open_project"); visible: App.projectNone; onClicked: App.openProject() }
                Button { text: qsTrId("autocode.menu.new_project"); visible: App.projectNone; onClicked: App.newProject() }
                TreeView {
                    id: projectTree
                    Layout.fillHeight: true
                    palette.highlight: Theme.document.highlight
                    palette.highlightedText: Theme.document.highlightedText
                    model: App.projectTree
                    textRole: "label"
                    onActivated: App.projectTreeActivated(index)
                }
            }
        }
