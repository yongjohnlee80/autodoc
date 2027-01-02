        // AutoCode's menus, in the place of AutoDoc's: the project's in File, the KB's and the todos' under
        // Workspace. What AutoDoc has and this hasn't is named, with why, in layout_test.go.
        Menu {
            title: qsTrId("autodoc.main.file")
            MenuItem { text: qsTrId("autodoc.main.new_file"); onTriggered: App.newFile() }
            MenuItem { text: qsTrId("autodoc.main.open_file"); onTriggered: App.openFileDialog() }
            MenuItem { text: qsTrId("autodoc.main.recent_files"); onTriggered: App.openRecent() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autocode.menu.new_project"); onTriggered: App.newProject() }
            MenuItem { text: qsTrId("autocode.menu.open_project"); onTriggered: App.openProject() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.save"); onTriggered: App.save() }
            MenuItem { text: qsTrId("autodoc.main.reload_from_disk"); onTriggered: App.reload() }
            MenuItem { text: qsTrId("autodoc.main.close_buffer"); onTriggered: App.closeBuffer() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.preview_html"); onTriggered: App.previewHTML() }
            MenuItem { text: qsTrId("autodoc.main.open_with_default_app"); onTriggered: App.openWithDefaultApp() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.exit"); onTriggered: App.quit() }
        }
        Menu {
            title: qsTrId("autocode.menu.workspace")
            MenuItem { text: qsTrId("autocode.menu.kb"); onTriggered: App.pickWorkspace() }
            MenuItem { text: qsTrId("autocode.menu.manage_kbs"); onTriggered: App.manageWorkspaces() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autocode.menu.notes"); onTriggered: App.toggleExplorer() }
            MenuItem { text: qsTrId("autocode.menu.open_note"); onTriggered: App.openPicker() }
            MenuItem { text: qsTrId("autocode.menu.search_notes"); onTriggered: App.openSearch() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.links_spc_l"); onTriggered: App.toggleRelations() }
            // ---- the relation views' menu items (the GUI's) ----
            MenuSeparator {}
            MenuItem { text: qsTrId("autocode.menu.todos"); onTriggered: App.openTodos() }
            MenuItem { text: qsTrId("autocode.menu.new_store"); onTriggered: App.todoNew() }
            MenuItem { text: qsTrId("autocode.menu.load_store"); onTriggered: App.todoLoad() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autocode.menu.search_models"); onTriggered: App.openAIModels() }
        }
        Menu {
            title: qsTrId("autodoc.main.go")
            MenuItem { text: qsTrId("autodoc.main.buffers"); onTriggered: App.openBuffers() }
            MenuItem { text: qsTrId("autodoc.main.outline"); onTriggered: App.openOutline() }
            MenuItem { text: qsTrId("autodoc.main.widget"); onTriggered: App.openWidgets() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.notifications"); onTriggered: App.openNotices() }
        }
        Menu {
            title: qsTrId("autodoc.main.search_2")
            MenuItem { text: qsTrId("autodoc.main.find_in_page"); onTriggered: App.openFindInPage() }
            MenuItem { text: qsTrId("autodoc.main.find_next"); onTriggered: App.findAgainNext() }
            MenuItem { text: qsTrId("autodoc.main.find_previous"); onTriggered: App.findAgainPrevious() }
            MenuItem { text: qsTrId("autodoc.main.clear_find"); onTriggered: App.clearFind() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.command_line_ctrl"); onTriggered: App.openCommandLine() }
        }
        Menu {
            title: qsTrId("autodoc.main.view")
            MenuItem { text: qsTrId("autocode.menu.tree"); onTriggered: App.toggleProjectTree() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.arrange_panel"); onTriggered: App.arrangePanel() }
            MenuItem { text: qsTrId("autodoc.main.reset_panel_layout"); onTriggered: App.resetPanelLayout() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.status_line"); checkable: true; checked: App.statusShown; onTriggered: App.toggleStatusLine() }
            MenuItem { text: qsTrId("autodoc.main.hide_the_menu_bar"); checkable: true; checked: App.menuAutoHide; onTriggered: App.toggleMenuBar() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.wrap_long_lines"); checkable: true; checked: App.editorWrap; onTriggered: App.toggleWrap() }
            MenuItem { text: qsTrId("autodoc.main.line_numbers"); checkable: true; checked: App.lineNumbers; onTriggered: App.toggleLineNumbers() }
            Menu {
                title: qsTrId("autodoc.main.indentation_marks")
                MenuItem { text: qsTrId("autodoc.main.1_off");                  group: "indentMarks"; checked: App.indentMarksOff;        onTriggered: App.setIndentMarks("off") }
                MenuItem { text: qsTrId("autodoc.main.2_on_the_cursor_s_line"); group: "indentMarks"; checked: App.indentMarksCursorLine; onTriggered: App.setIndentMarks("cursorLine") }
                MenuItem { text: qsTrId("autodoc.main.3_on_every_line");        group: "indentMarks"; checked: App.indentMarksAll;        onTriggered: App.setIndentMarks("all") }
            }
            MenuItem { text: qsTrId("autodoc.main.image_previews"); checkable: true; checked: App.imagePreviews; onTriggered: App.toggleImagePreviews() }
            // golib draws no separator with nothing after it: in a terminal, where these hide, none
            MenuSeparator {}
            MenuItem { text: qsTrId("autocode.menu.zoom_in"); visible: App.gui; onTriggered: App.zoomWindow("in") }
            MenuItem { text: qsTrId("autocode.menu.zoom_out"); visible: App.gui; onTriggered: App.zoomWindow("out") }
            MenuItem { text: qsTrId("autocode.menu.actual_size"); visible: App.gui; onTriggered: App.setZoom(100) }
        }
        Menu {
            title: qsTrId("autodoc.main.terminal_options")
            MenuItem { text: qsTrId("autodoc.main.terminal"); checkable: true; checked: App.terminalShown; onTriggered: App.toggleTerminal() }
            MenuItem { text: qsTrId("autodoc.main.sessions"); onTriggered: App.openSessions() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.terminal_panel_keys"); checkable: true; checked: App.terminalPanelKeys; onTriggered: App.toggleTerminalPanelKeys() }
        }
        Menu {
            title: qsTrId("autodoc.main.options")
            Menu {
                title: qsTrId("autodoc.main.editor_mode")
                // a shared group makes these a radio set, as editor-qml's are
                MenuItem { text: qsTrId("autodoc.main.1_vim_modal");     group: "keymap"; checked: App.keymapVim;  onTriggered: App.setKeymap("vim") }
                MenuItem { text: qsTrId("autodoc.main.2_text_modeless");  group: "keymap"; checked: App.keymapText; onTriggered: App.setKeymap("text") }
            }
            Menu {
                title: qsTrId("autodoc.main.theme")
                // golib's themes, every one it ships (theme.go: builtinThemeRows), then the user's
                Instantiator {
                    model: App.builtinThemes
                    MenuItem { text: model.label; group: "theme"; checked: model.checked; onTriggered: App.useTheme(model.key) }
                }
                Instantiator {
                    model: App.userThemes
                    MenuItem { text: model.label; enabled: model.enabled; group: "theme"; checked: model.checked; onTriggered: App.useTheme(model.key) }
                }
            }
            Menu {
                title: qsTrId("autodoc.main.language")
                // each in its own script, the same in every language (language.go)
                MenuItem { text: "&1. English";            group: "language"; checked: App.language_en;    onTriggered: App.setLanguage("en") }
                MenuItem { text: "&2. 한국어";             group: "language"; checked: App.language_ko_KR; onTriggered: App.setLanguage("ko_KR") }
                MenuItem { text: "&3. 日本語";             group: "language"; checked: App.language_ja_JP; onTriggered: App.setLanguage("ja_JP") }
                MenuItem { text: "&4. 中文";               group: "language"; checked: App.language_zh_CN; onTriggered: App.setLanguage("zh_CN") }
                MenuItem { text: "&5. Español";            group: "language"; checked: App.language_es;    onTriggered: App.setLanguage("es") }
                MenuItem { text: "&6. Português (Brasil)"; group: "language"; checked: App.language_pt_BR; onTriggered: App.setLanguage("pt_BR") }
            }
            // what draws the window (renderer.go), taken as it opens: the terminal draws in its own
            Menu {
                title: qsTrId("autodoc.main.renderer")
                visible: App.gui
                MenuItem { text: qsTrId("autodoc.main.renderer_auto");   group: "renderer"; checked: App.rendererAuto;   onTriggered: App.setRenderer("auto") }
                MenuItem { text: qsTrId("autodoc.main.renderer_opengl"); group: "renderer"; checked: App.rendererOpenGL; onTriggered: App.setRenderer("opengl") }
            }
            // who draws the window's title bar (titlebar.go), taken as it opens: the system, or AutoCode
            Menu {
                title: qsTrId("autodoc.main.title_bar")
                visible: App.gui
                MenuItem { text: qsTrId("autodoc.main.title_bar_system"); group: "titleBar"; checked: App.titleBarSystem; onTriggered: App.setTitleBar("system") }
                MenuItem { text: qsTrId("autocode.menu.title_bar_own");    group: "titleBar"; checked: App.titleBarOwn;    onTriggered: App.setTitleBar("own") }
            }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.editor_preferences"); onTriggered: App.openPrefs() }
            // the window's fonts and zoom (fonts.go): a terminal draws in its own, and hides these
            MenuItem { text: qsTrId("autodoc.main.fonts_and_zoom"); visible: App.gui; onTriggered: App.openFonts() }
        }
        Menu {
            title: qsTrId("autodoc.main.plugins")
            Instantiator {
                model: App.plugins
                DelegateChooser {
                    role: "kind"
                    DelegateChoice { roleValue: "item"; MenuItem { text: model.label; enabled: model.enabled; onTriggered: App.pluginEntry(model.target) } }
                    DelegateChoice { roleValue: "submenu"; Menu { title: model.label
                        Instantiator { model: model.rows; MenuItem { text: model.label; enabled: model.enabled; onTriggered: App.pluginEntry(model.target) } } } }
                }
            }
            // scripts' rows (menurows.go): a row, or a submenu of a script's rows (autodoc.menu's menu)
            Instantiator {
                model: App.luaMenus
                DelegateChooser {
                    role: "kind"
                    DelegateChoice { roleValue: "item"; MenuItem { text: model.label; enabled: model.enabled; onTriggered: App.luaMenu(model.target) } }
                    DelegateChoice { roleValue: "submenu"; Menu { title: model.label
                        Instantiator { model: model.rows; MenuItem { text: model.label; enabled: model.enabled; onTriggered: App.luaMenu(model.target) } } } }
                }
            }
            // every plugin's commands, by plugin: the SPC p card, which says so when there are none
            MenuItem { text: qsTrId("autodoc.main.commands_spc_p"); onTriggered: App.openPluginChooser() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.browse_the_registry"); onTriggered: App.browseRegistry() }
            MenuItem { text: qsTrId("autodoc.main.add_from_a_git_url"); onTriggered: App.startAddPlugin() }
            MenuItem { text: qsTrId("autodoc.main.manage_plugins"); onTriggered: App.managePlugins() }
        }
        Menu {
            title: qsTrId("autodoc.main.help")
            MenuItem { text: qsTrId("autodoc.main.keys"); onTriggered: help.open() }
            MenuItem { text: qsTrId("autodoc.main.about"); onTriggered: about.open() }
            MenuSeparator {}
            MenuItem { text: qsTrId("autodoc.main.restart_backend"); onTriggered: App.startRestart() }
        }
