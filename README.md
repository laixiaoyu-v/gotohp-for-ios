# gotohp for iOS

[xob0t/gotohp](https://github.com/xob0t/gotohp) 的非官方中文 iOS 移植版，用于把照片和视频上传到自己的 Google Photos 账号。项目使用 Go、Wails v3 和 Vue，沿用上游的 [MIT 许可证](LICENSE)。

## 功能

- **同步未上传**：扫描已授权的 iOS 相册，跳过已确认存在的项目，只补传 Google Photos 缺少的原件。支持增量同步和完整复查。
- **从相册选择照片 / 视频**：通过系统相册多选，直接分段读取编辑前的原始文件。查重和上传过程中，gotohp 不会写入媒体副本或缓存；只存于 iCloud 的原件由 iOS 按需下载。
- **实况照片**：开启「配对 Apple 实况照片」后，原图及其配对视频会作为同一项提交。从相册上传不会删除相册原件。
- **从文件选择**：可以上传「文件」App 里的照片和视频。
- **导入电脑端配置**：直接导入 Windows 版 gotohp 的 `gotohp.config`，保留账号和上传设置。应用还提供「复制登录地址」和电脑端登录说明。

## 实机测试

**v0.13.0 已在 iPhone 12 Pro（iOS 15.7）上通过实机测试。** 一次增量同步处理了 26 项：补传 1 项，索引跳过 25 项，失败待重试 0 项。

点击截图可查看原尺寸。

| 上传首页 | 同步方式 | 查重与补传进度 |
| :---: | :---: | :---: |
| [<img src="docs/screenshots/upload-home.png" alt="上传首页" width="230">](docs/screenshots/upload-home.png) | [<img src="docs/screenshots/sync-options.png" alt="选择增量同步或完整复查" width="230">](docs/screenshots/sync-options.png) | [<img src="docs/screenshots/sync-progress.png" alt="查重与补传进度" width="230">](docs/screenshots/sync-progress.png) |

| 增量同步结果 | 上传设置 |
| :---: | :---: |
| [<img src="docs/screenshots/sync-results.png" alt="增量同步结果：补传 1 项、索引跳过 25 项" width="230">](docs/screenshots/sync-results.png) | [<img src="docs/screenshots/upload-settings.png" alt="上传设置" width="230">](docs/screenshots/upload-settings.png) |

## 安装与使用

应用面向 **iOS 15.0 及以上的 arm64 设备**，安装还需要设备和系统版本支持 [TrollStore](https://github.com/opa334/TrollStore)。

1. 从 [Releases](https://github.com/laixiaoyu-v/gotohp-for-ios/releases) 的 **Assets** 下载 `gotohp.ipa`，也可按下文从源码构建。将 IPA 传到 iPhone，用 TrollStore 打开并安装。沿用早期 iOS 版的 Bundle ID，可以覆盖安装。
2. 在电脑端 gotohp 添加账号后，将 `%APPDATA%\gotohp\gotohp.config` 私下传到手机。在应用中点「导入电脑端 gotohp.config」，从「文件」App 选择它。也可以点「添加 Google 账号」，按页面提示完成登录。配置含账号凭证，不要上传到仓库或贴进 Issue。
3. 点「从相册选择照片 / 视频」并授权读取所选项目。如果只授权了部分照片，请确保要上传的项目也在授权范围内。使用实况照片时，检查设置中的「配对 Apple 实况照片」是否开启，尤其是导入过旧配置时。

### 同步未上传

在首页选中 Google 账号，点「同步未上传」，核对目标账号后开始。应用在前台处理系统可见且已授权的照片和视频；仅在 iCloud 的原件由 iOS 按需下载。

- **开始增量同步**：第一次逐项检查；以后按相册项目版本和账号复用本机结果，只处理新增、变更或上次未完成的项目。索引只保存元数据、文件指纹和查重结果；不写入媒体副本。
- **完整复查并补传**：重新向该账号查重，可用于云端删除过文件后的复查。未变更的项目复用原件指纹。可随时停止，已确认的结果会保留。
- 查重按原件字节匹配，剪辑或转码后的版本可能无法匹配。查重失败的项目会留到下次重试。同步不会删除相册或云端原件。
- 配对实况照片时，如果云端只匹配到一个组成文件，会列为「实况不完整」。若只匹配到静态照片且你已开启「将已有照片升级为实况照片」，同步会补传配对视频。若两份原件均匹配，会跳过；查重无法核实它们在云端是否仍配对。

## 从源码构建 IPA

### GitHub Actions

在本仓库的 **Actions → Build iOS IPA (TrollStore) → Run workflow** 选择分支并运行。工作流在 macOS 上直接从仓库源码构建，无需 GitHub Secrets 或 Apple 开发者证书。

构建成功后，在该次运行的 **Artifacts** 下载 `gotohp-ios-ipa`，解压取出 `gotohp.ipa`。构建产物保留 1 天。

### 本地 macOS

需要安装 Xcode（含 iOS 16.4 或更新的 SDK，应用最低运行版本仍为 iOS 15.0）、Go（版本见 [`go.mod`](go.mod)）、Node.js 与 npm（Node 版本见 [`frontend/.node-version`](frontend/.node-version)）、Python 3 和 [Homebrew](https://brew.sh/)。在仓库根目录运行：

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0-beta.21
export PATH="$(go env GOPATH)/bin:$PATH"
brew install ldid
wails3 task ios:package:ipa IOS_PLATFORM=device TROLLSTORE=true
```

IPA 输出到 `bin/gotohp.ipa`。构建会生成 iOS 所用的 Wails bindings，再编译前端和 arm64 应用。

## 目录

| 路径 | 内容 |
| --- | --- |
| [`build/ios/`](build/ios/) | iOS 构建、打包和 PhotoKit 相册读取 |
| [`core/`](core/) | 配置、去重和上传逻辑 |
| [`frontend/`](frontend/) | 中文 Vue 界面 |
| [`.github/workflows/build-ios.yml`](.github/workflows/build-ios.yml) | GitHub Actions 构建流程 |

## 贡献与许可

欢迎提交 Issue 或 Pull Request。反馈时请注明应用版本、设备型号、iOS 版本与复现步骤，并删去日志里的账号凭证。

原项目由 [xob0t](https://github.com/xob0t) 开发，版权及许可见 [`LICENSE`](LICENSE)。iOS 安装包内附原项目许可证和构建时收集的第三方许可证。此移植版与 Google 无隶属关系。

如果你基于本项目修改并公开发布，欢迎在 README 或发布说明中注明「基于 gotohp for iOS 修改」，并附上本仓库链接。这是署名建议。分发时须按 MIT 许可证保留原有的版权声明和许可文本。
