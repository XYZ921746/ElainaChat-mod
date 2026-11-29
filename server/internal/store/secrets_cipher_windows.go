//go:build windows

package store

// Windows：用 DPAPI（CryptProtectData / CryptUnprotectData）加密密钥表。
// 密钥由 Windows 按「当前用户 + 本机」派生，拷走 data/ 到别的机器或别的账户都解不开。
// 不需要用户再记一个密码，也不引入任何第三方依赖（直接 syscall 到 crypt32.dll）。

import (
	"errors"
	"syscall"
	"unsafe"
)

var (
	crypt32            = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtect   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotect = crypt32.NewProc("CryptUnprotectData")
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procLocalFree      = kernel32.NewProc("LocalFree")
)

// dataBlob 对应 Win32 的 DATA_BLOB。
type dataBlob struct {
	size uint32
	data *byte
}

func newBlob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{size: uint32(len(b)), data: &b[0]}
}

func (b dataBlob) bytes() []byte {
	if b.size == 0 || b.data == nil {
		return nil
	}
	return unsafe.Slice(b.data, b.size)
}

// entropy 是附加的熵：同机其它程序即便调用 DPAPI 也解不开（它不知道这段固定串）。
// 这不是秘密（在二进制里可反编译），但把"任何同用户程序都能解"收窄成"知道格式的程序才能解"，
// 挡住的是随手写的通用解密工具，真正的威胁模型仍是「拷走 data/」。
var dpapiEntropy = []byte("ElainaChat.Mod/secrets/v1")

func platformCipherAvailable() bool { return true }

func platformCipherName() string { return "dpapi" }

func platformEncrypt(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, nil
	}
	in := newBlob(plain)
	entropy := newBlob(dpapiEntropy)
	var out dataBlob
	ret, _, err := procCryptProtect.Call(
		uintptr(unsafe.Pointer(&in)),
		0, // 描述串
		uintptr(unsafe.Pointer(&entropy)),
		0, // 保留
		0, // 提示结构
		0, // flags：默认绑当前用户
		uintptr(unsafe.Pointer(&out)),
	)
	if ret == 0 {
		return nil, errors.New("DPAPI 加密失败：" + err.Error())
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.data)))
	// 必须复制出来：LocalFree 之后 out.data 指向的内存就失效了。
	encrypted := make([]byte, out.size)
	copy(encrypted, out.bytes())
	return encrypted, nil
}

func platformDecrypt(cipherText []byte) ([]byte, error) {
	if len(cipherText) == 0 {
		return nil, nil
	}
	in := newBlob(cipherText)
	entropy := newBlob(dpapiEntropy)
	var out dataBlob
	ret, _, err := procCryptUnprotect.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		uintptr(unsafe.Pointer(&entropy)),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&out)),
	)
	if ret == 0 {
		return nil, errors.New("DPAPI 解密失败（凭据换了机器或账户，或文件损坏）：" + err.Error())
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.data)))
	plain := make([]byte, out.size)
	copy(plain, out.bytes())
	return plain, nil
}
