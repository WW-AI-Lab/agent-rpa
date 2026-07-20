## ADDED Requirements

### Requirement: 会话租约向回放暴露底层浏览器句柄
会话租约 SHALL 向护栏内的回放消费方暴露其底层 `BrowserNode` 会话句柄（契约客户端 + `SessionHandle` + 当前 `PageRef`），使 0 Token 回放能取用一个经会话池正常 `Acquire` 得到的会话执行确定性回放。该暴露 SHALL 为只读借用：会话生命周期、按域并发/速率护栏、暖复用与计数仍归会话池单点，回放结束后 SHALL 经租约 `Release` 归还会话，配额释放 SHALL NOT 旁路会话池（守 I-3）。回放消费方 SHALL NOT 绕过 `Acquire` 另开到驱动的连接。

#### Scenario: 回放经租约取得浏览器句柄
- **WHEN** 回放经会话池 `Acquire` 取得一个身份/档位匹配的会话租约
- **THEN** 回放从租约取得可用的 `BrowserNode` 客户端与 `SessionHandle` 交给解释器执行，全程未新建旁路连接

#### Scenario: 回放归还后护栏计数释放
- **WHEN** 一次回放完成并经租约 `Release` 归还会话
- **THEN** 该域并发计数相应释放、会话按暖复用策略进入 `Parked` 或按 TTL/LRU 回收，计数不泄漏、不重复

#### Scenario: 空池时回放安全失败
- **WHEN** 未启用驱动（空池）时回放尝试 `Acquire`
- **THEN** 租约获取返回结构化错误，回放 Run 安全失败，daemon 不崩溃（守 I-6）
