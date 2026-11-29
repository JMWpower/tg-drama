package tgclient

import (
	"context"
	"fmt"

	"github.com/gotd/td/tg"

	"tgdrama/internal/storage"
)

// dramaFolderTitle 短剧分组在 Telegram 里的文件夹名。
const dramaFolderTitle = "短剧"

// OrganizeResult 把短剧频道整理进「短剧」分组的结果。
type OrganizeResult struct {
	FolderID  int      `json:"folder_id"`
	Folder    string   `json:"folder"`
	Organized []string `json:"organized"`  // 本次进入分组的频道名
	Already   []string `json:"already"`    // 加入前就已在分组里的频道名
	Failed    []string `json:"failed"`     // 整理失败的频道名
	FailErr   []string `json:"failed_err"` // 与 Failed 一一对应的错误
}

// OrganizeDramaChannels 把给定的短剧频道放进 Telegram 的「短剧」分组：
//
//   - 没有「短剧」分组时新建一个（ID 取现有分组最大 ID + 1，至少为 2，
//     1 是系统归档）；已有时复用它，并把新频道并进原有成员；
//   - 分组建好后频道就归属该分组了：messages.updateDialogFilter 的
//     IncludePeers 就是指派本身，不需要再调 folders.editPeerFolders
//     （实测它对自定义分组一律报 FOLDER_ID_INVALID，还会把全部频道标失败）。
//   - 分组必须带 Emoticon：实测不带表情的 updateDialogFilter 会建成
//     DialogFilterChatlist（共享文件夹类型），而不是普通分组，且下次
//     GetDialogFilters 也认不出它是「短剧」分组。
//   - 新 ID 要算上所有类型的分组（含 Chatlist）：只数 DialogFilter 会
//     跟已有的 Chatlist 撞 ID（实测撞上 id=2，之后每次都建在同一个 ID 上）。
//
// 一个聊天在 Telegram 里只能属于一个分组，所以「短剧」分组本身就是
// 归档方式：分组里的频道不会出现在主聊天列表里，只在「短剧」页签里。
// 若用户想要的是系统归档（文件夹 1），把 FolderID 改成 1 即可，
// 但那样频道就进归档、不在「短剧」分组里了，两者不可兼得。
func (s *Service) OrganizeDramaChannels(ctx context.Context, chats []*storage.Chat) (*OrganizeResult, error) {
	api := s.API()
	if api == nil {
		return nil, ErrNotAuthorized
	}
	res := &OrganizeResult{
		Folder:    dramaFolderTitle,
		Organized: []string{},
		Already:   []string{},
		Failed:    []string{},
		FailErr:   []string{},
	}
	// 入参只取能精确定位的频道（要有 access_hash）。
	type peerInfo struct {
		peer tg.InputPeerClass
		id   int64
		name string
	}
	var peers []peerInfo
	seen := map[int64]bool{}
	for _, c := range chats {
		if c == nil || c.TgChatID == 0 || c.AccessHash == 0 || seen[c.TgChatID] {
			continue
		}
		seen[c.TgChatID] = true
		name := c.Name
		if name == "" {
			name = c.Username
		}
		if name == "" {
			name = fmt.Sprintf("%d", c.TgChatID)
		}
		peers = append(peers, peerInfo{
			peer: &tg.InputPeerChannel{ChannelID: c.TgChatID, AccessHash: c.AccessHash},
			id:   c.TgChatID,
			name: name,
		})
	}
	if len(peers) == 0 {
		return nil, fmt.Errorf("没有可整理的频道（缺少 access_hash）")
	}

	// 现有分组：找「短剧」，顺便算新 ID。
	// 新 ID 要算上所有带 ID 的分组类型：只数 DialogFilter 会跟已有的
	// Chatlist 撞 ID（Chatlist 也有 ID，实测 id=2 的短剧 Chatlist 就是
	// 这样撞出来的，之后每次整理都建在同一个 ID 上，频道永远进不去）。
	filters, err := api.MessagesGetDialogFilters(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取分组失败: %w", err)
	}
	folderID := 0
	maxID := 1 // 1 是系统归档，自定义分组从 2 起
	existing := map[int64]bool{}
	for _, f := range filters.GetFilters() {
		switch df := f.(type) {
		case *tg.DialogFilter:
			if df.ID > maxID {
				maxID = df.ID
			}
			// 只复用普通分组：Chatlist 是共享文件夹类型，不当作短剧分组复用。
			if df.Title.Text == dramaFolderTitle {
				folderID = df.ID
				for _, p := range df.IncludePeers {
					if pc, ok := p.(*tg.InputPeerChannel); ok {
						existing[pc.ChannelID] = true
					}
				}
			}
		case *tg.DialogFilterChatlist:
			if df.ID > maxID {
				maxID = df.ID
			}
		}
	}
	if folderID == 0 {
		folderID = maxID + 1
	}
	res.FolderID = folderID

	// 合并：原有成员 + 本次频道（去重）。
	include := make([]tg.InputPeerClass, 0, len(peers))
	included := map[int64]bool{}
	for _, p := range peers {
		if existing[p.id] {
			res.Already = append(res.Already, p.name)
			continue
		}
		included[p.id] = true
		include = append(include, p.peer)
	}
	// 原有成员也要留在 IncludePeers 里，否则更新分组会把它们踢出去。
	for _, f := range filters.GetFilters() {
		df, ok := f.(*tg.DialogFilter)
		if !ok || df.ID != folderID {
			continue
		}
		for _, p := range df.IncludePeers {
			if pc, ok := p.(*tg.InputPeerChannel); ok && !included[pc.ChannelID] {
				included[pc.ChannelID] = true
				include = append(include, p)
			}
		}
	}
	if len(include) == 0 {
		// 全部已在分组里，无需更新。
		return res, nil
	}

	// 建/更新分组：IncludePeers 就是指派，调用成功频道即进入该分组。
	// Emoticon 必带：不带时服务器建成的是 DialogFilterChatlist（共享文件夹），
	// 不是普通分组。返回的 bool 也要验：服务器可能返回 false（没建上）却不报错。
	ok, err := api.MessagesUpdateDialogFilter(ctx, &tg.MessagesUpdateDialogFilterRequest{
		ID: folderID,
		Filter: &tg.DialogFilter{
			ID:           folderID,
			Title:        tg.TextWithEntities{Text: dramaFolderTitle},
			Emoticon:     "🎬",
			IncludePeers: include,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("创建/更新「%s」分组失败: %w", dramaFolderTitle, err)
	}
	if !ok {
		return nil, fmt.Errorf("创建/更新「%s」分组被服务器拒绝", dramaFolderTitle)
	}
	for _, p := range peers {
		if !existing[p.id] {
			res.Organized = append(res.Organized, p.name)
		}
	}
	return res, nil
}
