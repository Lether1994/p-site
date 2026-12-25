package server

// DockIcon is a selectable built-in icon for Dock (external link) entries.
type DockIcon struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	SVG  string `json:"svg"`
}

const dockSVGOpen = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">`

var dockIconList = []DockIcon{
	{ID: "globe", Name: "地球", SVG: dockSVGOpen + `<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14.5 14.5 0 0 1 0 18a14.5 14.5 0 0 1 0-18z"/></svg>`},
	{ID: "gamepad", Name: "游戏", SVG: dockSVGOpen + `<rect x="2" y="7" width="20" height="11" rx="5"/><path d="M7 11v3M5.5 12.5h3"/><circle cx="16" cy="11.5" r="1"/><circle cx="18.5" cy="14" r="1"/></svg>`},
	{ID: "book", Name: "书籍", SVG: dockSVGOpen + `<path d="M4 5.5A2.5 2.5 0 0 1 6.5 3H20v16H6.5A2.5 2.5 0 0 0 4 21.5z"/><path d="M4 19a2.5 2.5 0 0 1 2.5-2.5H20"/></svg>`},
	{ID: "link", Name: "链接", SVG: dockSVGOpen + `<path d="M10 14a4 4 0 0 0 5.66 0l3-3a4 4 0 0 0-5.66-5.66l-1 1"/><path d="M14 10a4 4 0 0 0-5.66 0l-3 3a4 4 0 1 0 5.66 5.66l1-1"/></svg>`},
	{ID: "code", Name: "代码", SVG: dockSVGOpen + `<path d="m9 8-5 4 5 4"/><path d="m15 8 5 4-5 4"/><path d="m13 6-2 12"/></svg>`},
	{ID: "music", Name: "音乐", SVG: dockSVGOpen + `<path d="M9 18V6l11-2v12"/><circle cx="6.5" cy="18" r="2.5"/><circle cx="17.5" cy="16" r="2.5"/></svg>`},
	{ID: "video", Name: "视频", SVG: dockSVGOpen + `<rect x="2.5" y="5" width="14" height="14" rx="2.5"/><path d="m16.5 10 5-3v10l-5-3z"/></svg>`},
	{ID: "image", Name: "图片", SVG: dockSVGOpen + `<rect x="3" y="4" width="18" height="16" rx="2.5"/><circle cx="8.5" cy="9.5" r="1.5"/><path d="m4 17 5-5 4 4 3-3 4 4"/></svg>`},
	{ID: "cloud", Name: "云", SVG: dockSVGOpen + `<path d="M7 18a4.5 4.5 0 0 1-.5-8.97A6 6 0 0 1 18.2 9.4 4 4 0 0 1 17.5 18z"/></svg>`},
	{ID: "mail", Name: "邮件", SVG: dockSVGOpen + `<rect x="2.5" y="5" width="19" height="14" rx="2.5"/><path d="m3 7 9 6 9-6"/></svg>`},
	{ID: "star", Name: "星标", SVG: dockSVGOpen + `<path d="m12 3 2.7 5.6 6.1.9-4.4 4.3 1 6.1L12 17l-5.4 2.9 1-6.1L3.2 9.5l6.1-.9z"/></svg>`},
	{ID: "chat", Name: "聊天", SVG: dockSVGOpen + `<path d="M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12z"/></svg>`},
}

var dockIconByID = func() map[string]string {
	m := make(map[string]string, len(dockIconList))
	for _, ic := range dockIconList {
		m[ic.ID] = ic.SVG
	}
	return m
}()

const defaultDockIcon = "globe"
