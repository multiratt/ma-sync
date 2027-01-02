package websetup

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"ma-rocknix/internal/logging"
)

const maxSDUploadBytes = 256 << 20 // 256 MiB per file

var sdAllowedAudioExts = map[string]bool{
	".mp3":  true,
	".flac": true,
	".ogg":  true,
	".opus": true,
	".wav":  true,
	".m4a":  true,
	".aac":  true,
}

func (s *Server) sdMusicDir() string {
	if s.comp.SDMusicDir != "" {
		return s.comp.SDMusicDir
	}
	if s.cfg != nil && s.cfg.MusicDir != "" {
		return s.cfg.MusicDir
	}
	return ""
}

func (s *Server) SDManagerURL() string {
	if s.localIP == "" {
		return ""
	}
	return fmt.Sprintf("http://%s:%d/sd?t=%s", s.localIP, s.port, s.token)
}

func (s *Server) triggerSDRescan() (int, error) {
	if s.comp.OnSDChanged != nil {
		return s.comp.OnSDChanged()
	}
	return 0, nil
}

// resolveSDPath validates rel stays strictly within root using canonical absolute paths.
func resolveSDPath(root, rel string) (string, string, error) {
	if strings.TrimSpace(root) == "" {
		return "", "", fmt.Errorf("SD music directory is not configured")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	rootAbs = filepath.Clean(rootAbs)

	cleaned := strings.TrimSpace(rel)
	cleaned = strings.ReplaceAll(cleaned, "\\", "/")
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return rootAbs, "", nil
	}
	if strings.Contains(cleaned, "\x00") {
		return "", "", fmt.Errorf("invalid path")
	}
	joined := filepath.Clean(filepath.Join(rootAbs, filepath.FromSlash(cleaned)))
	if joined != rootAbs && !strings.HasPrefix(joined, rootAbs+string(filepath.Separator)) {
		return "", "", fmt.Errorf("path escapes SD music directory")
	}
	relOut, err := filepath.Rel(rootAbs, joined)
	if err != nil || strings.HasPrefix(relOut, "..") {
		return "", "", fmt.Errorf("invalid relative path")
	}
	if relOut == "." {
		relOut = ""
	}
	return joined, filepath.ToSlash(relOut), nil
}

func isValidEntryName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return false
	}
	return true
}

func (s *Server) handleSDPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := strings.ReplaceAll(sdHTMLTemplate, "__TOKEN__", s.token)
	page = strings.ReplaceAll(page, "__MUSIC_DIR__", htmlEsc(s.sdMusicDir()))
	_, _ = w.Write([]byte(page))
}

func (s *Server) handleSDList(w http.ResponseWriter, r *http.Request) {
	root := s.sdMusicDir()
	if err := os.MkdirAll(root, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	absDir, relDir, err := resolveSDPath(root, r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	type sdEntry struct {
		Name  string `json:"name"`
		Path  string `json:"path"`
		IsDir bool   `json:"is_dir"`
		Size  int64  `json:"size"`
	}
	items := make([]sdEntry, 0, len(entries))
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), ".") {
			continue
		}
		info, ierr := de.Info()
		if ierr != nil {
			continue
		}
		rel := de.Name()
		if relDir != "" {
			rel = relDir + "/" + de.Name()
		}
		items = append(items, sdEntry{
			Name:  de.Name(),
			Path:  rel,
			IsDir: de.IsDir(),
			Size:  info.Size(),
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"music_dir": root,
		"path":      relDir,
		"items":     items,
	})
}

func (s *Server) handleSDMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid JSON"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if !isValidEntryName(name) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid folder name"})
		return
	}
	root := s.sdMusicDir()
	absParent, _, err := resolveSDPath(root, req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	target := filepath.Join(absParent, name)
	if _, _, err := resolveSDPath(root, filepath.Join(req.Path, name)); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	logging.Info("SD", "created folder %s", target)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSDUpload(w http.ResponseWriter, r *http.Request) {
	root := s.sdMusicDir()
	if err := os.MkdirAll(root, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	absDir, _, err := resolveSDPath(root, r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid multipart upload: " + err.Error()})
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	headers := r.MultipartForm.File["files"]
	if len(headers) == 0 {
		headers = r.MultipartForm.File["file"]
	}
	if len(headers) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "No files uploaded"})
		return
	}

	var uploaded []string
	var skipped []string
	for _, fh := range headers {
		base := filepath.Base(strings.ReplaceAll(fh.Filename, "\\", "/"))
		if !isValidEntryName(base) {
			skipped = append(skipped, fh.Filename+" (invalid name)")
			continue
		}
		ext := strings.ToLower(filepath.Ext(base))
		if !sdAllowedAudioExts[ext] {
			skipped = append(skipped, base+" (unsupported type)")
			continue
		}
		src, err := fh.Open()
		if err != nil {
			skipped = append(skipped, base+" (open failed)")
			continue
		}
		destPath := filepath.Join(absDir, base)
		partPath := destPath + ".part"
		dst, err := os.Create(partPath)
		if err != nil {
			_ = src.Close()
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		n, copyErr := io.Copy(dst, io.LimitReader(src, maxSDUploadBytes+1))
		_ = dst.Sync()
		_ = dst.Close()
		_ = src.Close()
		if copyErr != nil || n == 0 || n > maxSDUploadBytes {
			_ = os.Remove(partPath)
			if n > maxSDUploadBytes {
				skipped = append(skipped, base+" (exceeds 256MB)")
			} else {
				skipped = append(skipped, base+" (write error)")
			}
			continue
		}
		if err := os.Rename(partPath, destPath); err != nil {
			_ = os.Remove(partPath)
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		uploaded = append(uploaded, base)
	}
	count, _ := s.triggerSDRescan()
	logging.Info("SD", "uploaded %d file(s), skipped %d, total local=%d", len(uploaded), len(skipped), count)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"uploaded": uploaded,
		"skipped":  skipped,
		"total":    count,
	})
}

func (s *Server) handleSDRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path    string `json:"path"`
		NewName string `json:"new_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid JSON"})
		return
	}
	newName := strings.TrimSpace(req.NewName)
	if !isValidEntryName(newName) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid new name"})
		return
	}
	root := s.sdMusicDir()
	absSrc, relSrc, err := resolveSDPath(root, req.Path)
	if err != nil || relSrc == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Cannot rename root or invalid path"})
		return
	}
	absDst := filepath.Join(filepath.Dir(absSrc), newName)
	rootAbs, _ := filepath.Abs(root)
	if !strings.HasPrefix(absDst, filepath.Clean(rootAbs)+string(filepath.Separator)) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid destination path"})
		return
	}
	if err := os.Rename(absSrc, absDst); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	count, _ := s.triggerSDRescan()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "total": count})
}

func (s *Server) handleSDDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid JSON"})
		return
	}
	root := s.sdMusicDir()
	absTarget, relTarget, err := resolveSDPath(root, req.Path)
	if err != nil || relTarget == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Cannot delete root directory"})
		return
	}
	if err := os.RemoveAll(absTarget); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	count, _ := s.triggerSDRescan()
	logging.Info("SD", "deleted %s (total local=%d)", relTarget, count)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "total": count})
}

func (s *Server) handleSDRescan(w http.ResponseWriter, r *http.Request) {
	count, err := s.triggerSDRescan()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "total": count})
}

const sdHTMLTemplate = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>MA-Sync SD Card Music Manager</title>
<style>
  body { margin:0; padding:16px; background:#0d1117; color:#ebf0f6; font-family:system-ui,-apple-system,sans-serif; max-width:760px; margin-inline:auto; }
  h1 { font-size:19px; margin:0 0 4px; color:#58c4dd; }
  .sub { font-size:12px; color:#8e9bae; margin-bottom:14px; word-break:break-all; }
  .card { background:#161b24; border:1px solid #303a4d; border-radius:10px; padding:12px; margin-bottom:12px; }
  .row { display:flex; flex-wrap:wrap; gap:8px; align-items:center; }
  input[type=text] { flex:1; min-width:140px; padding:9px 10px; border-radius:8px; border:1px solid #384458; background:#0d1117; color:#ebf0f6; }
  button, a.btn { background:#222a38; color:#ebf0f6; border:1px solid #384458; border-radius:8px; padding:8px 12px; font-size:13px; text-decoration:none; cursor:pointer; }
  button.primary { background:#58c4dd; color:#0d1117; border-color:#58c4dd; font-weight:700; }
  button.danger { border-color:#da4f49; color:#f79a96; }
  .drop { border:2px dashed #384458; border-radius:10px; padding:18px; text-align:center; color:#8e9bae; cursor:pointer; margin-top:8px; }
  .drop.over { border-color:#58c4dd; color:#ebf0f6; }
  progress { width:100%; height:10px; margin-top:10px; display:none; }
  .item { display:flex; align-items:center; gap:8px; padding:10px 8px; border-bottom:1px solid #232b38; }
  .item:last-child { border-bottom:0; }
  .name { flex:1; word-break:break-word; }
  .name a { color:#ebf0f6; text-decoration:none; font-weight:600; }
  .size { font-size:11.5px; color:#8e9bae; white-space:nowrap; }
  .msg { font-size:12.5px; margin-top:8px; min-height:18px; color:#7de2ad; }
  .err { color:#f79a96; }
</style>
</head>
<body>
  <div class="row" style="justify-content:space-between">
    <div>
      <h1>SD Card Music Manager</h1>
      <div class="sub">Local folder: __MUSIC_DIR__</div>
    </div>
    <a class="btn" href="/?t=__TOKEN__">&larr; Setup / Phone</a>
  </div>

  <div class="card">
    <div class="row">
      <button onclick="goUp()">&uarr; Up</button>
      <strong id="curPath" style="flex:1;word-break:break-all">/</strong>
      <button onclick="rescan()">Rescan Library</button>
    </div>
  </div>

  <div class="card">
    <div class="row">
      <input id="folderName" type="text" placeholder="New folder name (e.g. Artist or Album)">
      <button class="primary" onclick="mkdir()">Create Folder</button>
    </div>
    <div class="drop" id="drop" onclick="document.getElementById('fileInput').click()">
      Tap or drop audio files here (.mp3, .flac, .ogg, .opus, .wav, .m4a, .aac)
    </div>
    <input id="fileInput" type="file" multiple accept=".mp3,.flac,.ogg,.opus,.wav,.m4a,.aac,audio/*" style="display:none" onchange="uploadFiles(this.files)">
    <progress id="prog" value="0" max="100"></progress>
    <div class="msg" id="msg"></div>
  </div>

  <div class="card" id="list">Loading...</div>

<script>
const TOKEN="__TOKEN__";
let curPath="";
function apiUrl(p){ return p + (p.includes("?") ? "&" : "?") + "t=" + encodeURIComponent(TOKEN); }
function setMsg(t, isErr){ const el=document.getElementById("msg"); el.textContent=t||""; el.className="msg"+(isErr?" err":""); }
function fmtSize(b){ if(b>=1<<20) return (b/(1<<20)).toFixed(1)+" MB"; if(b>=1<<10) return Math.round(b/1024)+" KB"; return b+" B"; }
function esc(s){ return String(s).replace(/&/g,"&amp;").replace(/</g,"&lt;").replace(/>/g,"&gt;").replace(/"/g,"&quot;"); }
async function load(path){
  curPath = path || "";
  document.getElementById("curPath").textContent = "/" + curPath;
  const r = await fetch(apiUrl("/api/sd/list?path="+encodeURIComponent(curPath)));
  const j = await r.json();
  if(!j.ok){ setMsg(j.error, true); return; }
  const box = document.getElementById("list");
  if(!j.items || j.items.length===0){ box.innerHTML="<div style='color:#8e9bae;padding:8px'>Empty folder</div>"; return; }
  box.innerHTML = j.items.map(it => {
    const label = it.is_dir
      ? "<a href='#' onclick=\"load('"+esc(it.path)+"');return false\">&#128193; "+esc(it.name)+"</a>"
      : "&#127925; "+esc(it.name);
    const sz = it.is_dir ? "" : fmtSize(it.size);
    return "<div class='item'><div class='name'>"+label+"</div><div class='size'>"+sz+"</div>"
      + "<button onclick=\"renameItem('"+esc(it.path)+"','"+esc(it.name)+"')\">Rename</button>"
      + "<button class='danger' onclick=\"delItem('"+esc(it.path)+"','"+esc(it.name)+"')\">Delete</button></div>";
  }).join("");
}
function goUp(){
  if(!curPath) return;
  const parts = curPath.split("/").filter(Boolean);
  parts.pop();
  load(parts.join("/"));
}
async function mkdir(){
  const name = document.getElementById("folderName").value.trim();
  if(!name) return;
  const r = await fetch(apiUrl("/api/sd/mkdir"), {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({path:curPath, name})});
  const j = await r.json();
  if(!j.ok){ setMsg(j.error, true); return; }
  document.getElementById("folderName").value="";
  setMsg("Folder created");
  load(curPath);
}
function uploadFiles(files){
  if(!files || !files.length) return;
  const fd = new FormData();
  for(const f of files) fd.append("files", f);
  const prog = document.getElementById("prog");
  prog.style.display="block"; prog.value=0;
  setMsg("Uploading "+files.length+" file(s)...");
  const xhr = new XMLHttpRequest();
  xhr.open("POST", apiUrl("/api/sd/upload?path="+encodeURIComponent(curPath)));
  xhr.upload.onprogress = e => { if(e.lengthComputable) prog.value = Math.round(e.loaded*100/e.total); };
  xhr.onload = () => {
    prog.style.display="none";
    try {
      const j = JSON.parse(xhr.responseText);
      if(!j.ok){ setMsg(j.error, true); return; }
      let m = "Uploaded "+(j.uploaded||[]).length+" file(s). Total local: "+j.total;
      if((j.skipped||[]).length) m += " (Skipped: "+j.skipped.join(", ")+")";
      setMsg(m, false);
      load(curPath);
    } catch(e){ setMsg("Upload failed", true); }
  };
  xhr.onerror = () => { prog.style.display="none"; setMsg("Network error during upload", true); };
  xhr.send(fd);
}
async function renameItem(path, oldName){
  const nn = prompt("Rename '"+oldName+"' to:", oldName);
  if(!nn || nn===oldName) return;
  const r = await fetch(apiUrl("/api/sd/rename"), {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({path, new_name:nn})});
  const j = await r.json();
  if(!j.ok){ setMsg(j.error, true); return; }
  setMsg("Renamed");
  load(curPath);
}
async function delItem(path, name){
  if(!confirm("Delete '"+name+"'?")) return;
  const r = await fetch(apiUrl("/api/sd/delete"), {method:"POST", headers:{"Content-Type":"application/json"}, body:JSON.stringify({path})});
  const j = await r.json();
  if(!j.ok){ setMsg(j.error, true); return; }
  setMsg("Deleted. Total local: "+j.total);
  load(curPath);
}
async function rescan(){
  const r = await fetch(apiUrl("/api/sd/rescan"), {method:"POST"});
  const j = await r.json();
  if(!j.ok){ setMsg(j.error, true); return; }
  setMsg("Rescan complete. Total local tracks: "+j.total);
}
const drop = document.getElementById("drop");
drop.ondragover = e => { e.preventDefault(); drop.classList.add("over"); };
drop.ondragleave = () => drop.classList.remove("over");
drop.ondrop = e => { e.preventDefault(); drop.classList.remove("over"); uploadFiles(e.dataTransfer.files); };
load("");
</script>
</body>
</html>
`
