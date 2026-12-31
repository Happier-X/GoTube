# Android 和 Windows 上的 JS 片源授权

GoTube 默认只允许脚本向账号已获授权的域名发送 HTTPS GET 请求。内置 `catvod` 模块无需下载。两端均支持为已审核、站长已固定摘要的纯 JS 片源单独开放 JSON 或表单 POST，以及按 SHA-256 固定版本的 ES 模块。DRPY 规则和 JAR 不读取这份清单。

## 配置本机清单

Android 在「片源与订阅 → JS 片源授权」选择 `gotube-js.json`，点「校验并预览授权」，逐项核对主脚本、目标地址和模块摘要后，确认「替换本机授权」。导入会替换当前站点和账号的整份清单。可查看已保存授权或撤销全部 JS 扩展授权。重新搜索后使用新的授权。清单不会随备份或 WebDAV 迁移。

Android 最多接受 16 个不同片源，POST 地址及模块合计不超过 64 个。启用扩展授权的脚本交由内置托管引擎执行。撤销授权后，经典脚本继续使用原有 Android 运行环境。

Windows 在 `%APPDATA%\GoTube\tvbox\gotube-js.json` 保存 UTF-8 JSON 数组。如果设置了 `GOTUBE_T3_DIR`，请把文件放在该目录下。只让可信的本机用户修改文件。安装或更新引擎无需把清单放进安装包。

```json
[
  {
    "site": "https://app.example",
    "siteKey": "movie",
    "jar": "https://feed.example/main.js",
    "sha256": "替换为主脚本的64位小写十六进制SHA-256",
    "ext": "",
    "post": ["https://feed.example/query"],
    "modules": {
      "https://feed.example/helper.js": "替换为模块的64位小写十六进制SHA-256"
    }
  }
]
```

将 `site` 填为登录的 GoTube 站点地址，`siteKey` 填为订阅片源的原始标识，`jar` 填为 JS 入口地址。`ext` 与已审核的初始化参数须逐字相同，没有参数时留空。使用前核查主脚本和每个依赖模块，按原始文件内容计算摘要。不要在文件里保存密码、Cookie、访问令牌。清单对本机当前系统用户生效，账号仍须有对应片源及域名权限。

- `post` 和 `modules` 均可省略，每项最多 32 个地址。每个地址须在片源获准的联网域名内，使用不含用户信息、端口、查询参数和片段的完整 HTTPS URL。POST 只匹配列出的精确地址。
- 每个 ES 模块都要单独登记。相对路径 `./helper.js` 按导入方 URL 解析后匹配。首次使用时校验模块摘要，后续复用同一份编译结果。模块与业务请求共用单次调用的 5 次请求额度，每个响应上限 192 KiB。
- POST 请求体最多 64 KiB，支持 `application/json`、`application/x-www-form-urlencoded`。GoTube 按正文类型重新设置 `Content-Type`，不转发脚本的其他请求头、登录信息或 Cookie，不跟随重定向。
- 清单文件最大 1 MiB。文件缺失、无法解析或当前片源的条目校验不通过时，回到默认限制。移除对应条目后，下一次调用重新读取授权。清单只授予额外能力，撤销片源本身请在 GoTube 站点管理页面操作。

## 脚本示例

```js
import { net } from "catvod";
import { toList } from "./helper.js";

export default {
  async search(word) {
    const reply = await net.req("https://feed.example/query", {
      method: "POST",
      postType: "json",
      data: { word }
    });
    return toList(JSON.parse(reply.content));
  }
};
```

省略 `postType` 并传入普通对象时使用表单编码。`catvod` 导出 `Spider`、`net`、`http`、`req`，支持具名导入和默认导入。Windows 的经典脚本还可以使用 `require("catvod")`、`module.exports`、`__jsEvalReturn` 或全局方法。`require` 只解析内置的 `catvod`。使用本机许可清单的外部模块请用 ES 导入语法。
