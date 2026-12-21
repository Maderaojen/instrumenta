# 檔案預覽的架構

## 要不要另外做一套架構？

要。格式很多（文字、圖片、Office、PDF、壓縮檔……），每種的讀法完全不同，有些還要外部程式。如果寫在 USB 工具的畫面裡，畫面程式會變得又長又亂，別的工具也沒辦法用。所以拆成四層，每層只依賴下面那層：

```
browseui   檔案瀏覽器         usb 工具和 view 工具都用它
   │
previewui  文字檢視器、圖片檢視器
   │            │
preview    termimg            格式 → 內容；圖片 → 終端機序列
   │
sys        執行外部程式、安裝套件
```

- `preview` 不知道畫面長怎樣，只回傳 `Result`：文字行（另外附上色版本）、圖片（`image.Image`）、資訊欄位、缺少的套件。可以單獨測試，也可以用在非互動的指令。
- `termimg` 不知道檔案格式，只負責把一張圖變成跳脫序列，並判斷終端機支援哪種協定。
- `previewui` 只負責顯示 `Result`，不知道內容是從哪種格式來的。
- `browseui` 只管資料夾，按 enter 時交給 `previewui`。它不知道隨身碟，`usb` 工具給它一個掛載點就能用。

## 新增一種格式

在 `internal/preview/` 寫一個實作 `Previewer` 的型別，再加進 `preview.go` 的 `registry`：

```go
type Previewer interface {
	Name() string
	Match(f File) bool                   // 看副檔名或開頭的 bytes（f.Head）
	Deps() []Dep                         // 需要的外部程式和對應的 apt 套件
	Preview(ctx context.Context, f File, lim Limits) (Result, error)
}
```

`registry` 依順序比對，第一個 `Match` 的就用它，所以比較特定的要放前面（例如 docx 其實也是 zip，Office 要排在壓縮檔前面）。缺少 `Deps` 時，`Open` 會回傳 `KindMissing`，畫面會自動出現安裝按鈕，不用另外寫。`Preview` 出錯時，`Open` 會退回只顯示檔案資訊，不會整個失敗。

## 安全

- 檔案內容和檔名裡的控制字元（ESC、C0、C1、方向覆寫字元）在 `preview.Clean` 換成 �，檔案沒辦法操控終端機。程式碼上色是在清掉控制字元之後才加的。
- 文字只讀前 4 MB；圖片先讀尺寸，超過 1.2 億像素就不解碼；zip 裡的單一檔案最多解開 32 MB，防止壓縮炸彈。
- 外部程式有 30 秒逾時，輸出有上限。

## 圖片為什麼在 Bubble Tea 外面畫

Bubble Tea 每次重畫都是一行一行比對文字，像素圖片的跳脫序列放不進去。所以圖片檢視器用 `tea.Exec` 暫時接管終端機：自己進出 alternate screen、直接讀按鍵，結束後再交還，回報最後停在哪個檔案，讓瀏覽器的游標跟著移過去。
