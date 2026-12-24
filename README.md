# instrumenta

互動式主機工具集。一個執行檔，用子指令選工具，全螢幕介面、方向鍵操作。只支援 Linux。

```sh
./install.sh            # 編譯並安裝到 ~/.local/bin/instrumenta；沒有 Go 會自動下載到 ~/.cache/instrumenta/go
./install.sh --check    # 只檢查：Go、執行檔、系統套件、PATH

instrumenta             # 主選單
instrumenta usb         # USB 隨身碟
instrumenta view [路徑]  # 瀏覽資料夾，或直接預覽一個檔案（預設是目前資料夾）
instrumenta --dry-run usb   # 需要 sudo 的操作只顯示指令，不執行
instrumenta doctor      # 列出缺少的系統程式與安裝指令
```

Go 只有編譯時需要，裝好之後 `~/.cache/instrumenta/go` 可以刪。編譯出來的執行檔不依賴 Go，複製到同架構的 Linux 就能跑。

### 兩種安裝方式

| 情況 | 怎麼裝、怎麼更新 |
|---|---|
| 自己的電腦（一般使用） | clone 這個 repo，跑 `./install.sh`；更新時 `git pull` 再跑一次 |
| 維護者的主機 | 部署工具照 [platform.json](platform.json) 建置 `main`，裝在 `~/.local/opt/instrumenta/`，`~/.local/bin/instrumenta` 是連過去的連結。不要在這種主機跑 `./install.sh`；跑了也會停下，不會蓋掉那個連結 |

一台主機只用一種。

## 工具

### usb：USB 隨身碟

插拔會自動更新（每 3 秒）。系統碟（掛著 `/`、`/boot`、`/home` 或 swap 的碟）一律不列出。

| 按鍵 | 功能 | 說明 |
|---|---|---|
| `o` | 查看內容 | 瀏覽檔案，可翻頁，enter 預覽檔案（同 `view` 工具）；沒掛載會先掛載 |
| `m` / `u` | 掛載／卸載 | 掛到 `/media/<使用者>/<名稱>`；FAT／exFAT／NTFS 的檔案歸使用者，中文檔名用 UTF-8 |
| `b` | 備份到電腦 | 先顯示要存到哪裡，可以改，下次會記得；第一次是「文件」資料夾。每次備份放在自己的 `<名稱>-<時間>/`，有進度；略過 Mac 的 `._*` 等檔案，讀不到的檔案會列出來 |
| `c` | 健康檢查 | 插上以來的讀寫錯誤、USB 連線重置、連線速度（USB3 碟只跑 USB2 會提醒），可整支讀取測試 |
| `t` | 真實容量測試 | 用 `f3probe` 寫入測試區塊再讀回，抓出謊報容量的山寨碟；碰到的區塊會先備份再放回，資料正常不會不見（缺 `f3` 時畫面上有安裝按鈕） |
| `w` | 清除並格式化 | exFAT（預設，三個系統通用）／FAT32／NTFS／ext4；可選整支寫零；讀不到檔案系統的碟也能清 |
| `n` | 重新命名 | 改碟的名稱 |
| `i` | 製作開機碟 | 把 ISO 寫進隨身碟，會自動找 `~/Downloads` 裡的映像檔。Windows 安裝 ISO 會自動改用下方的做法 |
| `e` | 安全退出 | 卸載並切斷電源 |

#### Windows 安裝隨身碟

Windows 的 ISO 是純 UDF，不是 hybrid 映像，用 `dd` 整個寫進去，UEFI 電腦（包括 Mac）開不了機。所以選到 Windows ISO 時（裡面有 `sources/install.wim` 或 `install.esd`，加上 `bootmgr.efi` 或 `efi/boot/bootx64.efi`），工具會改用以下做法：

1. 建立 GPT 分割表和一個 FAT32 分割區（名稱 `WIN11`／`WIN10`）。
2. 唯讀掛載 ISO（`-t udf`），用 `rsync` 複製所有檔案，有進度條。
3. `install.wim` 超過 FAT32 單檔 4 GB 上限時，用 `wimlib-imagex split` 切成每份 3800 MB 的 `install.swm`，安裝程式一樣讀得到。缺 `wimtools` 時畫面上有安裝按鈕。
4. 可選擇寫入 `autounattend.xml`（Windows 11 預設開啟，在確認畫面按 `tab` 切換，`ctrl+o` 看完整內容），效果和 Rufus 的同名選項一樣：
   - 跳過 TPM 2.0、安全開機、CPU、記憶體檢查
   - 允許用本機帳戶
   - 不自動啟用 BitLocker

   它不會選版本、填金鑰、動硬碟或建立帳號，這些都留給安裝的人自己選。

確認畫面會列出 ISO 的版本、組建號碼和裡面有哪些版本，資料都是直接讀 ISO 的 UDF 和 `install.wim` 的 XML，不需要 root。複製檔案可能超過 sudo 的 15 分鐘密碼期限，所以執行期間會自動延長。

Mac：開機時按住 Option，選「EFI Boot」。如果 Windows 11 新版（白色）安裝畫面還是擋下硬體檢查，改選「舊版安裝程式（Previous version of Setup）」。

安全設計：

- 會清掉資料的操作（格式化、寫入映像）要輸入裝置名稱（例如 `sdc`）才會執行，並先列出碟裡的內容
- 執行前一律列出要跑的指令
- 回報「防寫」的碟（側邊開關，或主控因記憶體老化把自己鎖住）會標成「防寫（唯讀）」，格式化、改名、寫入映像、容量測試都會停用並說明原因
- 讀不到儲存空間的碟（容量 0、`Medium not present`）會標成損壞。這種碟軟體無法清除，介面會直接說明，不會假裝清得掉
- 需要 root 時，畫面暫時交還終端機，讓 `sudo` 自己問密碼。程式本身不碰密碼，之後的指令都用 `sudo -n`
- 缺少的格式化工具（例如 `exfatprogs`）會在選格式時出現「［ 安裝 … ］」按鈕：按 `i` 或用滑鼠點就會安裝；直接按 enter 會先安裝再繼續。安裝時畫面暫時交還終端機，看得到 apt 的輸出，按 Enter 回來
- 有開滑鼠支援，要選取畫面上的文字時請按住 Shift

### view：檔案預覽

瀏覽資料夾，在檔案上按 enter 就能預覽。圖片會全螢幕顯示，用 ← → 切換同一個資料夾裡的其他圖片；其他檔案用可捲動的檢視器開啟。

| 類型 | 怎麼看 | 需要的套件 |
|---|---|---|
| 文字、程式碼、JSON | 自動判斷編碼（UTF-8／UTF-16／Big5／GB18030），程式碼上色，JSON 自動排版 | — |
| CSV／TSV | 對齊成表格 | — |
| JPEG／PNG／GIF／WebP／BMP／TIFF | 依照片方向轉正，`i` 顯示拍攝時間、相機、GPS | — |
| HEIC（iPhone 照片） | 同上 | `libheif-examples` |
| PSD | 合併後的畫面 | — |
| Word／PowerPoint／Excel（docx/pptx/xlsx）、ODF | 只取文字：段落、表格、每張投影片、每個工作表 | — |
| PDF | 文字（保留版面）與文件資訊 | `poppler-utils` |
| 舊版 Word（.doc） | 文字 | `antiword` |
| 影音 | 長度、解析度、編碼 | `ffmpeg` |
| zip／tar／tar.gz | 列出內容 | — |
| 其他 | 前 512 bytes 的十六進位 | — |

缺套件時畫面上會出現「［ 安裝 … ］」按鈕，按 `i` 或用滑鼠點就會安裝。

檢視器按鍵：`↑↓` 捲動、空白／`b` 翻頁、`g`／`G` 到開頭／結尾、`/` 搜尋、`n`／`N` 下一個／上一個符合、`w` 切換自動換行、`i` 檔案資訊、`esc` 返回。

圖片怎麼畫由終端機決定：iTerm2、WezTerm 用 iTerm2 的圖片協定，kitty、Ghostty 用 kitty 的協定，經 SSH 連進來時也會依 `LC_TERMINAL` 判斷；其他終端機用色塊（▀）畫低解析度的預覽。tmux 裡會自動包一層讓圖片通過（tmux 要開 `set -g allow-passthrough on`）。如果判斷錯誤，可以用 `INSTRUMENTA_IMAGE=iterm2|kitty|blocks` 指定。

檔案內容和檔名裡的控制字元會先拿掉才顯示，檔案沒辦法控制終端機（例如改標題、清畫面）。大檔只讀前 4 MB，圖片超過 1.2 億像素不解碼，壓縮檔最多解開 32 MB。

## 開發

```sh
go test ./...
go vet ./...
go run ./cmd/instrumenta --dry-run usb
```

| 位置 | 內容 |
|---|---|
| `scripts/build.sh` | 編譯；`install.sh` 和 `platform.json` 都用它 |
| `cmd/instrumenta/` | 入口、主選單、`doctor` |
| `internal/tui/` | 主選單的項目、工具怎麼交還畫面、交給 specula 的設定 |
| `internal/sys/` | 執行指令、sudo、串流 `dd` 進度、dry-run |
| `internal/usb/` | 偵測（lsblk、sysfs、核心紀錄）與各操作的計畫，沒有介面，可單獨測試 |
| `internal/usbui/` | USB 工具的畫面 |
| `internal/udf/` | 不掛載、不需 root 就能讀 UDF 映像檔（Windows ISO 的檔案系統）；`udftest` 在測試裡產生小映像 |
| `internal/winiso/` | 辨識 Windows 安裝 ISO、讀 `install.wim` 的版本資訊、產生 `autounattend.xml` |

每個操作先產生一份步驟清單（`[]sys.Step`），預覽、dry-run、測試和實際執行都用同一份。

新增工具：在 `internal/` 加一個套件，提供 `New(dryRun bool) tea.Model`，再登記到 `cmd/instrumenta/main.go` 的 `tools`。工具要離開時送出 `tui.BackMsg`。

放什麼、不放什麼，見 [docs/scope.md](docs/scope.md)。

看檔案的部分（瀏覽、預覽、圖片）和共用的配色、清單在獨立的套件 [specula](https://github.com/Maderaojen/specula)，架構與怎麼新增格式見它的 [docs/design.md](https://github.com/Maderaojen/specula/blob/main/docs/design.md)。

## 同一位作者的其他工具

- [Tessera Janus](https://github.com/Maderaojen/tessera-janus)：在同一台電腦上同時使用多個 Claude Code、
  Codex 或 Copilot CLI 帳號。
- [Tessera Hestia](https://github.com/Maderaojen/tessera-hestia)：用手機操作電腦終端機裡的 AI 工具。
- [Foruli](https://github.com/Maderaojen/foruli)：將終端機裡的資料夾分組，不會搬動它們。
- [specula](https://github.com/Maderaojen/specula)：在終端機裡看檔案，包括文字、圖片、
  PDF、Office 文件和壓縮檔。

## 授權

MIT，見 [LICENSE](LICENSE)。
