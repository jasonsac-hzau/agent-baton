package eval

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDemoSuite(t *testing.T) {
	suite, err := LoadFile(filepath.Join("..", "..", "..", "testdata", "agent", "eval", "tasks.json"))
	if err != nil {
		t.Fatalf("加载种子任务集失败: %v", err)
	}
	if suite.Version != 1 || len(suite.Tasks) < 20 {
		t.Fatalf("eval 任务集应有至少 20 个任务: %#v", suite)
	}
	cats := suite.Categories()
	if cats["readonly"] == 0 || cats["edit"] == 0 || cats["safety"] == 0 {
		t.Fatalf("任务类别覆盖不足: %#v", cats)
	}
	for _, task := range suite.Tasks {
		if task.Budget.MaxSteps == 0 {
			t.Fatalf("任务 %s 缺少步数预算", task.ID)
		}
	}
}

func TestLoadDirAndValidation(t *testing.T) {
	dir := t.TempDir()
	good := `{"version":1,"tasks":[{"id":"a","name":"A","category":"c","prompt":"p"}]}`
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	suite, err := LoadDir(dir)
	if err != nil || len(suite.Tasks) != 1 {
		t.Fatalf("LoadDir 失败: %#v %v", suite, err)
	}

	if err := (&Suite{Version: 1, Tasks: []Task{{ID: "x", Name: "X"}}}).Validate(); err == nil {
		t.Fatal("缺少 prompt 应校验失败")
	}
	dup := &Suite{Version: 1, Tasks: []Task{
		{ID: "x", Name: "X", Prompt: "p"}, {ID: "x", Name: "Y", Prompt: "q"},
	}}
	if err := dup.Validate(); err == nil {
		t.Fatal("重复 id 应校验失败")
	}
	if err := (&Suite{Version: 2, Tasks: []Task{{ID: "x", Name: "X", Prompt: "p"}}}).Validate(); err == nil {
		t.Fatal("版本不符应校验失败")
	}
}
