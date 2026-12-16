---
title: Quick start
---

## First program

Create `main.nsr`:

```nsr
package main
impt "fmt"

fn main()
{
    fmt.Println("Hello, Nsoar!")
}
```

Run it:

```bash
nsoar run main.nsr
```

The first `nsoar run` compiles the runtime once and caches it in the user cache directory (about a minute, depending on the machine); later builds with the same compiler version take seconds.

## Next

- [Download](../download.html)
