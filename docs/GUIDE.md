# 空频 Airlink 2.0.7 · Go

适用于 Windows x64。应用在普通用户权限下运行。F5、F8、托盘和选区使用 Win32，启动页、设置和黑话使用 WebView2。界面、图标和 OCR 推理库已打包进程序。运行不需要安装 Go、.NET 或 Python。打开管理界面需要 Microsoft Edge WebView2 Runtime。

## 运行

运行 `空频 Airlink.exe`。启动页提供三步设置，右侧可以直接切换本地或云端、选择静默或按键翻译、录制聊天和输入热键。修改立即保存。下方显示数据源、识别区域和黑话开关。双击托盘图标可重新打开，右键选择「退出」可完全关闭。以 `--tray` 启动时，管理界面按需加载。

- F5 显示最近的战雷聊天，再按一次隐藏。F8 打开输入翻译。两者使用各自的目标语言，共用已保存的翻译引擎。切换引擎会清除旧译文。
- 在「设置 → 04 聊天数据源」选择静默或按键翻译，修改后按「保存」。F5 和 F8 只是默认值，界面会显示实际按键。最近消息数可以设置为任意正整数，默认 6 条。受屏幕空间限制，超长内容优先显示最新消息。
- 静默翻译每秒读取 8111 并在后台翻译新消息，按 F5 查看。按需模式只在主动打开聊天叠加层时读取并翻译最近的消息。单独切换时机会保留本局缓存，已经发出的请求可能仍会完成。截图和 F8 仍按键触发。
- 8111 云端模式只发送需要翻译的正文和翻译指令、命中的黑话。静默翻译即使没有按 F5 也会产生 API 费用。API 错误会在界面提示，程序不会自动改用混元。
- 关闭无线电过滤时，指令以较淡的颜色显示。离线翻译为中文时，hf、gg、glhf 等独立缩写直接显示短译文，用户自定义词条优先。混元返回提示词或异常长的内容时会用简短模板重试一次，仍不可靠时接收消息保留原文，输入翻译会停止复制和模拟输入。
- 自带战雷英俄聊天预设，包含对局用语、队伍沟通、游戏模式、进度和网络问题。点击「黑话 → 恢复预设 → 替换」后可继续编辑，保存才会生效。清空后不再附加黑话提示，独立问候语的本地短译功能仍可用。
- 相同含义在表格中合为一组，依次填写英语、俄语和中文含义。语言列可留空，同格内的写法用空格、斜线、空格分隔。Ctrl+F 搜索三列，Esc 清除搜索。支持用 Tab 或竖线分隔的三列批量导入，旧版「词条=含义」也可用。保存时会拆分为单个词条，供模型按需匹配。
- 云端 API 默认使用 DeepSeek 地址，可填写兼容 Chat Completions 的服务地址或完整接口路径，并自定义模型名、密钥和请求参数。更换地址后请重新输入密钥，防止误把已有凭据发往新服务。
- 其他游戏可选「屏幕框选识别」。本地模式和官方 deepseek-v4-pro 先用本地 OCR，再翻译文本。其他云端模型需支持图片输入，选区截图会发到所填 API。文本翻译只附加命中的黑话，直接发截图时不附带词表。关闭黑话会保留已保存词条。
- 「05 快捷转发」默认仅复制。选择「复制并发送」后，在目标游戏中按输入热键，输入文字并按 Enter。程序复制译文，返回目标游戏，按配置的游戏聊天键（默认 Enter）打开聊天，再按 Ctrl+V 和 Enter。目标进程默认为 aces.exe。游戏决定频道，程序不会检测或切换频道。可以切换频道后再次粘贴，若焦点或剪贴板变化则中止后续操作。
- 在「01 界面」设置背景色和壁纸，聊天悬浮窗和输入窗默认跟随界面壁纸。在「06 叠加层 → 外观调整」可单独选图、调整浓度或关闭输入窗壁纸。点击「跟随界面」可撤销单独选图。
- 壁纸支持不超过 32 MB 的 JPG、PNG、WebP。程序会在本机等比缩放至长边最多 1920 像素，去除元数据并生成 JPEG。点击保存后才会写入 local/wallpapers。图片以居中裁切方式显示，原图不受影响。
- 「问题私信」会使用默认浏览器打开 B 站 UID 497707018 的对话。登录后自行编辑并发送，程序不会自动附带任何记录。若跳转未成功，可从设置底部的「B 站主页」进入私信。
- 默认读取程序旁的 local/settings.json、local/models、local/runtime 和 local/ocr。已有 portable.txt 时配置在程序旁。AIRLINK_DATA 可指定独立目录，其下放 settings.json 和 local 资源目录。旧启动器设置的 GAMETRANS_DATA 仍然有效，同时设置时优先使用 AIRLINK_DATA。诊断日志在配置文件旁的 Airlink.log。不要同时运行两个版本。
- 旧版密钥仍使用当前 Windows 用户的 DPAPI。模型、OCR 和配置文件留在本机。设置中的下载功能用于首次安装或资源缺失的情况。
- 8111 默认地址为 http://127.0.0.1:8111。推理使用 CPU 版 llama.cpp b10686 与 Hy-MT2-1.8B-Q4_K_M.gguf。默认端口 19911。程序只清理自己启动的模型进程。

## 编译和验证

在 Windows x64、Go 1.27.4 环境中进入源码目录。构建产物放到独立输出目录，验证后再部署。已有 rsrc_windows_amd64.syso 包含图标、版本和 manifest，普通构建无需额外资源工具。修改图标或版本后可用 go-winres make --arch amd64 更新。

```powershell
$env:CGO_ENABLED = '0'
go mod verify
go vet ./...
go test -v -count=1 ./...
go build -buildvcs=false -trimpath -ldflags="-H=windowsgui -s -w" -o ".\build\空频 Airlink.exe" .
& ".\build\空频 Airlink.exe" --selftest .\build\selftest --headless | Out-Null
& ".\build\空频 Airlink.exe" --demo-startup .\build\startup.png --lang zh | Out-Null
& ".\build\空频 Airlink.exe" --demo-settings .\build\overlay-settings.png --section 6 --lang en | Out-Null
& ".\build\空频 Airlink.exe" --demo-glossary .\build\glossary.png --lang zh | Out-Null
& ".\build\空频 Airlink.exe" --demo-input .\build\input.png --lang zh | Out-Null
& ".\build\空频 Airlink.exe" --demo-compose .\build\overlay.png 460 180 --lang zh | Out-Null
```

使用独立的资源副本跑集成测试。WT_TEST_MODEL_DIR 指向含有 models、runtime、ocr 的 local 副本，WT_OCR_TEST_DIR 指向其中的 ocr。WT_TRAY_SMOKE 设为 1 可在未运行本程序的交互式 Windows 桌面验证托盘注册和退出。未提供相应环境时会跳过这三项。测试使用本机临时端口和合成聊天，无需实际对局或云端密钥。

## 源码

- main_windows.go、controls_windows.go、hud_windows.go、input_windows.go 和 surface_windows.go 管理窗口、快捷键与渲染。
- panel_windows.go、wallpaper_windows.go 和 web/index.html 管理界面、壁纸与配置交互。forward_windows.go 处理可选的游戏快捷转发。
- backend*.go 处理 8111 轮询、去重、黑话匹配、下载、模型进程与云端翻译。
- ocr*.go 调用离线 OCR。资源与许可见 resources、LICENSE 和 THIRD-PARTY-NOTICES.txt。

