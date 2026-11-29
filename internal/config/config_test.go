package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultDiskCacheMB(t *testing.T) {
	c := Default()
	if c.Stream.DiskCacheMB != 2048 {
		t.Fatalf("默认磁盘缓存应为 2048MB（README），实际 %d", c.Stream.DiskCacheMB)
	}
	if c.Stream.ChunkKB != 1024 || c.Stream.CacheMB != 128 {
		t.Fatalf("默认 chunk/cache 应为 1024/128，实际 %d/%d", c.Stream.ChunkKB, c.Stream.CacheMB)
	}
}

func TestLoadDiskCacheMBExplicitZeroKeepsDisabled(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("stream:\n  disk_cache_mb: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Stream.DiskCacheMB != 0 {
		t.Fatalf("显式 disk_cache_mb: 0 应保持关闭，实际 %d", c.Stream.DiskCacheMB)
	}
}

func TestLoadDiskCacheMBOmittedDefaultsTo2048(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("server:\n  listen: \":5278\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Stream.DiskCacheMB != 2048 {
		t.Fatalf("没写 disk_cache_mb 时应默认 2048MB，实际 %d", c.Stream.DiskCacheMB)
	}
}

func TestChunkKBIsMultipleOf4(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte("stream:\n  chunk_kb: 101\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Stream.ChunkKB%4 != 0 {
		t.Fatalf("chunk_kb 应取整到 4KB 倍数，实际 %d", c.Stream.ChunkKB)
	}
}
