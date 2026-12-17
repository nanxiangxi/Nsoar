---
title: window 声明
---

```nsr
view! {
    <window title="My Application" width={1200} height={800}
            x={100} y={100} frameless={false} always_on_top={false}
            resizable={true} hidden={false}
            min_width={400} min_height={300} max_width={1920} max_height={1080}>
        ...
    </window>
}
```

- 属性名对应 `WindowSpec` 字段：`title`、`width`、`height`、`x`、`y`、`always_on_top`、
  `frameless`、`resizable`、`hidden`、`min_width`、`min_height`、`max_width`、`max_height`。
- 布尔属性可简写（`hidden` 等价 `hidden={true}`）。
- `AppOptions` 里也可给 `title` / `width` / `height` 作缺省值（view 声明优先）。
