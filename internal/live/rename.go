package live

import "strings"

// RenameSource 把已发布数据里旧名字的源原地改成新名字（改名成功后调用）。
//
// 已发布的数据（channels / bySource / groups / 缓存）都按源名做键，
// 库里改名后两边就对不上了：Reconcile 按新名字去 bySource 里取，一个都取不到，
// 会把整个源的数据当成「已删除」抹掉，缓存也跟着写空。改名后紧跟的
// SyncOrRetry 若失败、或被「数量骤减保护」判定为异常而返回缓存，
// 用户订阅里这个源就一直是空的，直到下一轮同步成功。
//
// 这里在 Reconcile 之前先把键搬过去，搬完再裁，就不会误判成删除。
func (m *Manager) RenameSource(oldName, newName string) {
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if oldName == "" || newName == "" || oldName == newName {
		return
	}

	m.mu.Lock()
	bySource := make(map[string][]Channel, len(m.bySource))
	for k, v := range m.bySource {
		if k == oldName {
			bySource[newName] = renameChannels(v, oldName, newName)
			continue
		}
		bySource[k] = v
	}
	list := m.channels
	if len(list) > 0 {
		cp := make([]Channel, len(list))
		copy(cp, list)
		for i := range cp {
			if cp[i].Source == oldName {
				cp[i].Source = newName
			}
		}
		list = cp
	}
	m.mu.Unlock()

	// 重新发布一次让分组标题也跟上；bySource 已经是改好名字的，不要让它再分组
	if len(list) > 0 || len(bySource) > 0 {
		m.publishWith(list, bySource)
	}
	m.saveCache(list, bySource)
}

// renameChannels 复制一份并把归属源名改掉。
func renameChannels(list []Channel, oldName, newName string) []Channel {
	out := make([]Channel, len(list))
	copy(out, list)
	for i := range out {
		if out[i].Source == oldName {
			out[i].Source = newName
		}
	}
	return out
}
