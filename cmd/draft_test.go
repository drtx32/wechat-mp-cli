package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveDraftUsesFrontmatterAndFirstImageCover(t *testing.T) {
	resetDraftCreate := draftCreate
	defer func() { draftCreate = resetDraftCreate }()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "imgs"), 0o700); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	mdPath := filepath.Join(dir, "article.md")
	if err := os.WriteFile(mdPath, []byte(`---
title: FM Title
author: Alice
summary: FM summary
sourceUrl: https://example.com/source
need_open_comment: 1
---

# Ignored Heading

Body text.

![cover](imgs/cover.png)
`), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	draftCreate = draftInputOptions{markdownFile: mdPath, needOpenComment: -1, onlyFansCanComment: -1, uploadImages: true}

	resolved, err := resolveDraft(draftCreate)
	if err != nil {
		t.Fatalf("resolveDraft() error = %v", err)
	}
	if resolved.Title != "FM Title" || resolved.Author != "Alice" || resolved.Digest != "FM summary" {
		t.Fatalf("resolved metadata = %#v", resolved)
	}
	if resolved.SourceURL != "https://example.com/source" {
		t.Fatalf("SourceURL = %q", resolved.SourceURL)
	}
	if resolved.CoverSource != "first_local_inline_image" {
		t.Fatalf("CoverSource = %q", resolved.CoverSource)
	}
	if filepath.Base(resolved.CoverFile) != "cover.png" {
		t.Fatalf("CoverFile = %q", resolved.CoverFile)
	}
	if resolved.NeedOpenComment == nil || *resolved.NeedOpenComment != 1 {
		t.Fatalf("NeedOpenComment = %#v", resolved.NeedOpenComment)
	}
}

func TestValidateCoverCrop(t *testing.T) {
	for _, value := range []string{"", "0_0_0.701493_1", "0.701493_0_1_1", "0.0_0_1.000000_1"} {
		if got, err := validateCoverCrop("--pic-crop-235-1", value); err != nil || got != value {
			t.Errorf("validateCoverCrop(%q) = %q, %v", value, got, err)
		}
	}
	for _, value := range []string{"0_0_1", "0,0,1,1", "-0.1_0_1_1", "0_0_1.000001_1", "0_0_0.1234567_1", "0_1_1_0", "0_0_0_1", "NaN_0_1_1"} {
		if _, err := validateCoverCrop("--pic-crop-1-1", value); err == nil {
			t.Errorf("validateCoverCrop(%q) should fail", value)
		}
	}
}

func TestDraftCoverCropFieldsOptionalAndIndependent(t *testing.T) {
	for _, tc := range []struct{ horizontal, square string }{
		{}, {horizontal: "0_0_0.701493_1"}, {square: "0.701493_0_1_1"},
		{"0_0_0.701493_1", "0.701493_0_1_1"},
	} {
		r, err := resolveDraft(draftInputOptions{content: "<p>test</p>", picCrop2351: tc.horizontal, picCrop11: tc.square})
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]any{}
		r.addCoverCropFields(fields)
		info := r.coverInfo()
		if tc.horizontal == "" && tc.square == "" {
			if info != nil || len(fields) != 0 {
				t.Fatalf("empty options must omit cover_info: %v", fields)
			}
			continue
		}
		if info == nil || !reflect.DeepEqual(fields["cover_info"], info) {
			t.Fatalf("preview mismatch: %v", fields)
		}
		got := map[string]string{}
		for _, c := range info.CropPercentList {
			got[c.Ratio] = strings.Join([]string{c.X1, c.Y1, c.X2, c.Y2}, "_")
		}
		if got["2.35_1"] != tc.horizontal || got["1_1"] != tc.square {
			t.Fatalf("crops = %v; want %+v", got, tc)
		}
	}
}
