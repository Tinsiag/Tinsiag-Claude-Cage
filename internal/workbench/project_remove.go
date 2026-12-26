package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/desktopclient"
)

// beginProjectRemoval takes the operation lock, or answers the request and
// returns false. The caller releases the lock.
func (s *Server) beginProjectRemoval(w http.ResponseWriter) (ready, ok bool) {
	if !s.op.TryLock() {
		http.Error(w, "另一个操作仍在进行，请稍候", http.StatusConflict)
		return false, false
	}
	s.mu.Lock()
	closing, ready := s.closing, s.ready
	s.mu.Unlock()
	if closing || s.busy() {
		s.op.Unlock()
		http.Error(w, "环境正在处理其他操作，请稍后重试", http.StatusConflict)
		return false, false
	}
	return ready, true
}

// checkRemovalVMState refuses a removal while the environment may still use
// the folders but cannot be asked about it.
func (s *Server) checkRemovalVMState(ready bool) error {
	if ready {
		return nil
	}
	if running, err := controllerVMState(s.profile); err != nil || running {
		return errors.New("环境仍在运行或运行状态无法确认。请恢复连接，或保存工作并停止环境后再移除项目。")
	}
	return nil
}

func (s *Server) removeProject(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Workspace string `json:"workspace"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	ready, ok := s.beginProjectRemoval(w)
	if !ok {
		return
	}
	defer s.op.Unlock()
	path := input.Workspace
	if path == "" || isClientMountPath(path) {
		http.Error(w, "请选择已添加的项目；客户端共享请使用停止共享。", http.StatusBadRequest)
		return
	}
	projects, err := s.projectPaths()
	if err != nil {
		requestError(w, err)
		return
	}
	if !slices.Contains(projects, path) {
		jsonReply(w, map[string]string{"workspace": s.workspace()})
		return
	}
	if err := s.checkRemovalVMState(ready); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	folders, err := s.projectFolders(path)
	if err != nil {
		requestError(w, err)
		return
	}
	if err := s.checkProjectFoldersIdle(r.Context(), folders, ready); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := s.revokeProjectFolders(projects, folders); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, map[string]string{"workspace": s.workspace()})
}

// removeMissingProjects clears the listed folders that no longer exist. A
// folder that is back stays, and so do the other folders of its project.
func (s *Server) removeMissingProjects(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Paths []string `json:"paths"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if len(input.Paths) == 0 {
		http.Error(w, "请选择要清除的项目文件夹", http.StatusBadRequest)
		return
	}
	ready, ok := s.beginProjectRemoval(w)
	if !ok {
		return
	}
	defer s.op.Unlock()
	projects, err := s.projectPaths()
	if err != nil {
		requestError(w, err)
		return
	}
	missing, kept, affected := []string{}, []string{}, []string{}
	for _, path := range projects {
		if isClientMountPath(path) || !slices.Contains(input.Paths, path) {
			continue
		}
		if _, err := desktopclient.ValidateWorkspace(path, s.profile); !errors.Is(err, desktopclient.ErrWorkspaceMissing) {
			kept = append(kept, path)
			continue
		}
		folders, err := s.projectFolders(path)
		if err != nil {
			requestError(w, err)
			return
		}
		missing = append(missing, path)
		affected = append(affected, folders...)
	}
	if len(missing) > 0 {
		if err := s.checkRemovalVMState(ready); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err := s.checkProjectFoldersIdle(r.Context(), affected, ready); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err := s.revokeProjectFolders(projects, missing); err != nil {
			requestError(w, err)
			return
		}
	}
	jsonReply(w, map[string]any{"workspace": s.workspace(), "removed": missing, "kept": kept})
}

// revokeProjectFolders forgets the grants of folders and closes their shares.
// A project that loses its default folder ends; its other folders stay granted.
func (s *Server) revokeProjectFolders(projects, folders []string) error {
	saved, err := s.readSharedProjects()
	if err != nil {
		return err
	}
	filename := filepath.Join(s.profile, "projects.json")
	s.mu.Lock()
	preferences := s.preferences
	s.mu.Unlock()
	if slices.Contains(folders, preferences.Workspace) {
		// Preserve a legacy current grant before changing the selection. If a
		// later write fails, a retry can still find and remove this project.
		if !slices.Contains(saved.Paths, preferences.Workspace) {
			saved.Paths = append(saved.Paths, preferences.Workspace)
			if err = writePrivate(filename, saved); err != nil {
				return err
			}
		}
		preferences.Workspace = ""
		for _, project := range projects {
			if !slices.Contains(folders, project) && !isClientMountPath(project) {
				preferences.Workspace = project
				break
			}
		}
		if err = writePrivate(filepath.Join(s.profile, "workbench.json"), preferences); err != nil {
			return err
		}
		s.mu.Lock()
		s.preferences.Workspace = preferences.Workspace
		s.mu.Unlock()
	}
	deleteProject := func(value string) bool { return slices.Contains(folders, value) }
	saved.Paths = slices.DeleteFunc(saved.Paths, deleteProject)
	saved.Groups = slices.DeleteFunc(saved.Groups, func(g projectGroup) bool { return slices.Contains(folders, g.Workspace) })
	for i := range saved.Groups {
		saved.Groups[i].Folders = slices.DeleteFunc(saved.Groups[i].Folders, deleteProject)
	}
	if err = writePrivate(filename, saved); err != nil {
		return err
	}
	s.detachProjectFolders(folders)
	return nil
}

func (s *Server) checkProjectFoldersIdle(ctx context.Context, folders []string, ready bool) error {
	if len(folders) == 0 {
		return nil
	}
	s.mu.Lock()
	preferences := s.preferences
	for use := range s.hostCLIUses {
		for _, folder := range folders {
			if slices.Contains(use.folders, folder) || slices.Contains(use.extra, folder) {
				s.mu.Unlock()
				return errors.New("请先结束正在使用此目录的 Cage 命令，再移除项目。")
			}
		}
	}
	s.mu.Unlock()
	projects, err := s.projectPaths()
	if err != nil {
		return err
	}
	for _, terminal := range s.terminals.snapshot() {
		if slices.Contains(folders, terminal["workspace"].(string)) && terminal["closed"] != true {
			return errors.New("请先关闭此项目的终端，再移除项目。会话历史会保留。")
		}
	}
	if ready && sharedCLILauncher(claudeTerminalCommand(preferences)) {
		granted := make(map[string]bool, len(projects))
		for _, project := range projects {
			granted[project] = true
		}
		_, err = s.mobileCLI.summaries(s.profile, granted, false)
		if err == nil {
			err = s.discoverTerminalConversations(ctx, projects)
		}
		if err != nil {
			return errors.New("暂时无法核对运行中的会话。请恢复会话连接，或保存工作并停止环境后再移除项目。")
		}
	}
	s.mobileCLI.mu.Lock()
	active := false
	for _, run := range s.mobileCLI.active {
		active = active || slices.Contains(folders, run.record.Workspace)
	}
	for id, running := range s.mobileCLI.running {
		active = active || ready && running && slices.Contains(folders, s.mobileCLI.catalog[id].Workspace)
	}
	s.mobileCLI.mu.Unlock()
	if active {
		return errors.New("请先结束此项目正在运行的会话，再移除项目。会话历史会保留。")
	}
	if ready {
		body, err := s.browserAction(ctx, "tabs", nil)
		var browser struct {
			Tabs []struct {
				Kind      string `json:"kind"`
				Workspace string `json:"workspace"`
			} `json:"tabs"`
		}
		if err != nil || json.Unmarshal(body, &browser) != nil || browser.Tabs == nil {
			return errors.New("暂时无法核对文件编辑器。请恢复浏览器连接，或保存工作并停止环境后再移除项目。")
		}
		for _, tab := range browser.Tabs {
			if tab.Kind == "editor" && slices.Contains(folders, tab.Workspace) {
				return errors.New("请先保存文件并关闭此项目的编辑器，再移除项目。")
			}
		}
	}
	return nil
}

func (s *Server) detachProjectFolders(folders []string) {
	for _, folder := range folders {
		s.mu.Lock()
		share := s.projectShares[folder]
		delete(s.projectShares, folder)
		s.mu.Unlock()
		if share != nil {
			share.close()
		}
		s.setProjectError(folder, nil)
	}
}

func (s *Server) replaceRemovedWorkspace(removed []string, replacement string) error {
	s.mu.Lock()
	preferences := s.preferences
	s.mu.Unlock()
	if !slices.Contains(removed, preferences.Workspace) {
		return nil
	}
	preferences.Workspace = replacement
	if err := writePrivate(filepath.Join(s.profile, "workbench.json"), preferences); err != nil {
		return err
	}
	s.mu.Lock()
	s.preferences.Workspace = replacement
	s.mu.Unlock()
	return nil
}
