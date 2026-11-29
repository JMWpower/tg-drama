package tgclient

import (
	"context"
	"fmt"

	"github.com/gotd/td/tg"
)

// SelfID 返回当前登录账号的 Telegram user ID（users.getUsers + InputUserSelf）。
// 结果缓存到退出登录为止；账号 ID 不会在一次登录会话里变。
// 换号检测用：新账号登录时，要提示加入之前账号已加入的短剧频道，
// 否则新账号没有任何数据。
func (s *Service) SelfID(ctx context.Context) (int64, error) {
	s.selfMu.Lock()
	if s.selfID != 0 {
		id := s.selfID
		s.selfMu.Unlock()
		return id, nil
	}
	s.selfMu.Unlock()

	api := s.API()
	if api == nil || !s.IsAuthorized() {
		return 0, ErrNotAuthorized
	}
	users, err := api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserSelf{}})
	if err != nil {
		return 0, fmt.Errorf("获取当前账号失败: %w", err)
	}
	for _, u := range users {
		if user, ok := u.(*tg.User); ok {
			s.selfMu.Lock()
			s.selfID = user.ID
			s.selfMu.Unlock()
			return user.ID, nil
		}
	}
	return 0, fmt.Errorf("拿不到当前账号")
}
