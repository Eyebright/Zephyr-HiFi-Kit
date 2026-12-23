// Command release-keygen creates the Ed25519 key pair that signs channel
// manifests. Run it once per rotation, outside the repository:
//
//	go run ./cmd/release-keygen -id zephyr-update-2027a -out /secure/path
//
// It writes <id>.key (the private half, 0600, for the release pipeline secret
// HIFIHUB_RELEASE_ED25519_PRIVATE) and prints the two lines that belong in the
// product: the base64 public key for internal/update/trust.go and the
// HIFIHUB_RELEASE_KEYS file entry that keeps the old root trusted during the
// overlap. Private material is never printed.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hifihub/server/internal/update"
)

func main() {
	id := flag.String("id", "", "key id, e.g. zephyr-update-2027a")
	out := flag.String("out", ".", "directory to write <id>.key into")
	force := flag.Bool("force", false, "overwrite an existing key file")
	flag.Parse()

	*id = strings.TrimSpace(*id)
	if *id == "" || !safeID(*id) {
		fmt.Fprintln(os.Stderr, "必须给出 -id，仅允许字母、数字、点、下划线、连字符")
		os.Exit(2)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fmt.Fprintln(os.Stderr, "生成密钥失败:", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*out, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "创建目录失败:", err)
		os.Exit(1)
	}
	path := filepath.Join(*out, *id+".key")
	if _, err := os.Stat(path); err == nil && !*force {
		fmt.Fprintf(os.Stderr, "%s 已存在，确认后用 -force 覆盖\n", path)
		os.Exit(1)
	}
	if err := os.WriteFile(path, []byte(hex.EncodeToString(priv.Seed())), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "写入私钥失败:", err)
		os.Exit(1)
	}
	fmt.Printf("私钥已写入 %s（hex 32 字节种子）\n", path)
	fmt.Printf("把它放进发布流水线 secret HIFIHUB_RELEASE_ED25519_PRIVATE，本机副本请移出仓库目录。\n\n")
	fmt.Println("internal/update/trust.go 的 embeddedReleaseKeys 增加一行：")
	fmt.Printf("\t%q: %q,\n", *id, update.PublicKeyBase64(pub))
	fmt.Println("\n轮换重叠期内网公钥文件（HIFIHUB_RELEASE_KEYS）追加一行：")
	fmt.Printf("%s %s\n", *id, update.PublicKeyBase64(pub))
}

func safeID(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return len(s) <= 64
}
