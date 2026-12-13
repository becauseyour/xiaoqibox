package store

import (
	"errors"
	"testing"
)

// TestRegisterWithInviteRollback 建用户失败时邀请码次数必须原样保留。
//
// 这条用例锁的是旧实现的一个真实缺陷：注册流程先提交 ConsumeInvite 扣掉一次
// 使用次数，再单独 INSERT users。只要第二步失败（用户名被并发抢注、磁盘满、
// 库被锁），次数就已经扣掉了，管理员得手动改 used_count 才能补回来。
func TestRegisterWithInviteRollback(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.CreateInvite("INV-1", 0, 5, 0); err != nil {
		t.Fatal(err)
	}

	// 先占住用户名，让后面那次注册在 INSERT 阶段撞 UNIQUE
	if _, err := st.CreateUser("alice", "hash", RoleUser, ""); err != nil {
		t.Fatal(err)
	}

	_, err = st.RegisterWithInvite("alice", "hash2", "INV-1")
	if err == nil {
		t.Fatal("用户名重复时应返回错误")
	}
	if !IsUsernameTaken(err) {
		t.Fatalf("应识别为用户名重复，实际: %v", err)
	}

	inv, err := st.InviteByCode("INV-1")
	if err != nil {
		t.Fatal(err)
	}
	if inv.UsedCount != 0 {
		t.Fatalf("注册失败不该消耗邀请码，used_count 实际为 %d", inv.UsedCount)
	}

	// 换个没被占用的用户名，应该能正常注册并把次数加上
	u, err := st.RegisterWithInvite("bob", "hash3", "INV-1")
	if err != nil {
		t.Fatalf("正常注册应成功: %v", err)
	}
	if u.ID == 0 || u.Username != "bob" || u.Role != RoleUser {
		t.Fatalf("返回的用户数据不对: %+v", u)
	}
	inv, err = st.InviteByCode("INV-1")
	if err != nil {
		t.Fatal(err)
	}
	if inv.UsedCount != 1 {
		t.Fatalf("注册成功后应消耗一次，used_count 实际为 %d", inv.UsedCount)
	}
}

// TestRegisterWithInviteRejectsBadCode 各种无效邀请码都要拒绝，且不建用户。
func TestRegisterWithInviteRejectsBadCode(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.CreateInvite("OFF", 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.SetInviteStatus(1, "disabled"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInvite("FULL", 0, 1, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterWithInvite("u1", "h", "FULL"); err != nil {
		t.Fatal(err)
	}

	cases := []string{"", "  ", "NOT-EXIST", "OFF", "FULL"}
	for _, code := range cases {
		_, err := st.RegisterWithInvite("someone", "h", code)
		if err == nil {
			t.Fatalf("邀请码 %q 应被拒绝", code)
		}
		if !IsInviteErr(err) {
			t.Fatalf("邀请码 %q 应识别为邀请码类错误，实际: %v", code, err)
		}
	}

	// 全程不该建出 someone
	if _, err := st.UserByName("someone"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("拒绝注册时不该建用户，实际: %v", err)
	}
	// FULL 已用掉唯一一次，第二次拒绝后次数不该继续增长
	inv, err := st.InviteByCode("FULL")
	if err != nil {
		t.Fatal(err)
	}
	if inv.UsedCount != 1 {
		t.Fatalf("超限拒绝后 used_count 不该变化，实际 %d", inv.UsedCount)
	}
}
