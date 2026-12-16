---
title: time
---

时间与日期（毫秒为单位）。

```nsr
impt "time"
```

| 函数 | 说明 |
|---|---|
| `time.NowUs()` / `time.NowMs()` / `time.UnixMs()` | 当前时间 |
| `time.Since(t0)` / `time.SinceMs(t0)` | 经过的时间 |
| `time.Civil(ms)` | 拆分为年月日时分秒 |
| `time.FormatDate(ms)` / `time.FormatClock(ms)` / `time.Format(ms)` | 格式化 |
| `time.FormatRFC3339(ms)` | RFC 3339 |
| `time.ParseDate(s)` / `time.ParseDateTime(s)` / `time.ParseRFC3339(s)` | 解析 |
| `time.LocalOffsetMinutes()` | 本地时区偏移 |
| `time.LoadZone(name)` / `time.FormatZone(ms, zone)` | 时区 |
