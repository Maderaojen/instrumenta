# instrumenta 放什麼

- 定下：2026-12-21
- 判斷：**需要人坐在終端機前看著、選擇、確認的主機操作工具。** 是的話才放這裡。

| 類型 | 放哪 | 例子 |
|---|---|---|
| 互動式的主機操作 | instrumenta | USB 隨身碟；之後可能有磁碟、網路、服務狀態 |
| 新主機的建置與維護腳本 | host-config | ssh、adb、security-patch、bootstrap |
| 所有專案共用的開發規範與交付工具 | dev-platform | 原則、CI、Renovate、host-deploy |
| 排程、部署、Fleet | tessera-fleet | heavy-run、fleet、land |

- 不放沒有人看著也要跑的東西（排程、常駐服務、CI）。這類放 host-config 或 tessera-fleet，需要時可以呼叫 instrumenta 的套件，或提供自己的指令。
- 每個工具都要能用 `--dry-run` 預覽需要 root 的操作，而且操作要先產生步驟清單，再交給畫面執行。
- 名稱：拉丁文「工具」，與 tessera、fabrica 同一系列。
- 維護者的主機由部署工具（rollout）照 `platform.json` 安裝與更新，和其他專案一樣；`./install.sh` 給其他人在自己的電腦上用。見 README「兩種安裝方式」。
