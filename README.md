# TangBot · 凌烟阁决

**[Windows 教程](#windows)**　|　**[Mac 教程](#mac)**　|　[开始使用](#开始使用)

## Windows

1. 在本仓库点 **Code → Download ZIP**。右键下载的压缩包，选“全部解压”。
2. 打开解压出来的文件夹（例如 `tangbot-main` 或 `tangbot`），在顶部地址栏输入 `powershell`，按回车后执行以下命令安装 Go。

   ```powershell
   winget install --id GoLang.Go --exact --source winget
   ```

   如果找不到 `winget`，到 [Go 官网](https://go.dev/dl/) 下载并安装 `windows-amd64.msi`，ARM 电脑选 `windows-arm64.msi`。

3. 在同一文件夹重新打开 PowerShell，用 `go version` 检查 Go 是否安装成功。显示 **1.26.11 或更高版本**即可。

   ```powershell
   go version
   ```

4. 设置 [Go 依赖下载代理](https://goproxy.cn/)，只需执行一次。

   ```powershell
   go env -w GOPROXY=https://goproxy.cn,direct
   ```

5. 编译程序。首次编译会自动下载依赖。

   ```powershell
   go build
   ```

6. 将生成的 `tangbot.exe` 放到桌面的独立文件夹。在新文件夹地址栏输入 `powershell`，回车后导入主号。

   ```powershell
   .\tangbot.exe -add master
   ```

## Mac

1. 在本仓库点 **Code → Download ZIP**。双击下载的压缩包，旁边会出现一个文件夹（例如 `tangbot-main` 或 `tangbot`）。
2. 打开“终端”，输入 `cd` 和一个空格，把解压出来的文件夹拖进终端，按回车即可进入该文件夹。

   一起粘贴下面两行，自动匹配芯片并从 [Go 官网](https://go.dev/dl/) 下载安装。

   ```sh
   curl -fL "https://go.dev/dl/go1.27.1.darwin-$(uname -m | sed 's/x86_64/amd64/').pkg" -o /tmp/go.pkg &&
   sudo installer -pkg /tmp/go.pkg -target /
   ```

   出现 `Password:` 时输入 **Mac 管理员登录密码**，输入时不显示字符，按回车确认。

3. 安装完成后，在当前终端执行下面两行。用 `go version` 检查 Go 是否安装成功，显示 **1.26.11 或更高版本**即可。

   ```sh
   export PATH="/usr/local/go/bin:$PATH"
   go version
   ```

4. 设置 [Go 依赖下载代理](https://goproxy.cn/)，只需执行一次。

   ```sh
   go env -w GOPROXY=https://goproxy.cn,direct
   ```

5. 编译程序。首次编译会自动下载依赖。

   ```sh
   CGO_ENABLED=0 go build .
   ```

6. 将生成的 `tangbot` 放到桌面的独立文件夹。用同样的 `cd` 方法进入新文件夹，导入主号。

   ```sh
   ./tangbot -add master
   ```

## 开始使用

### ① 导入主号，打开面板

在终端设置钱包密码（至少 12 个字符），输入主号助记词或私钥。核对地址后输入 `y`，备注可留空。

看到“已加入”后，**双击程序**，输入钱包密码，浏览器会自动打开。运行期间请保持终端开启。

### ② 添加子号

**用主号助记词派生**　打开 **设置 → 批量派生子号**。主号占用序号 `0`，首次派生时任选下表一行填写，点 **派生子号**。

| 参赛总数（含主号） | 起始序号 | 数量 |
| --- | :---: | :---: |
| 1 组 · 24 号 | `1` | `23` |
| 2 组 · 48 号 | `1` | `47` |
| 3 组 · 72 号 | `1` | `71` |

**使用其他助记词或私钥**　在程序所在文件夹打开另一个终端，按系统执行对应命令。

**Windows**

```powershell
.\tangbot.exe -add member
```

**Mac**

```sh
./tangbot -add member
```

输入钱包密码后，**可连续添加多个子号**。每次输入一组助记词或一个私钥，核对地址后输入 `y`，备注可留空。再次提示输入助记词或私钥时，直接回车即可结束。

回到 **设置**，点 **重新读取账号并上锁**，再解锁。

### ③ 准备参赛

主号备好 **FT 和 Gas**，子号无需预存。回到 **对局总览**，勾选参赛账号，再打开 **设置**。

1. **配套合约**　首次使用点 **部署新合约**。如果主号已有合约，填入地址后点 **核验并载入**。
2. **主号拜师**　填写师傅地址，选择宗门。已拜师可跳过。
3. **参赛准备**　点 **委托所选及主号**，等待完成后点 **加入名册**。主号参赛也要入册。
4. **子号拜师**　选择师傅和宗门分配方式，点 **预览子号拜师**，核对后确认。

> [!IMPORTANT]
> **拜师后无法更改。** 确认前请逐一核对主号和子号的师傅地址及宗门。

### ④ 打局与领奖

- **打局**　首次建议选 **打到 1 局**，每笔上限保持默认的 24 号。点 **开始轮回**，在 **运行日志** 查看进度。
- **领奖**　勾选账号，选好 FT 去向，再点 **领取奖励**。默认 **归集到主号**，所选已委托子号的全部 FT（含原有余额）都会转给主号。只想领奖就选 **留在子号**。

---

**备份与更新**　请单独备份助记词或私钥。更新时只替换程序，保留同目录的 `.tangbot` 钱包文件夹，切勿上传或分享。
