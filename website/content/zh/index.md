---
title: Nsoar
layout: home
---

<section class="hero">
<img class="hero-logo" src="../logo.svg" alt="Nsoar" width="112" height="112">
<h1 class="hero-title">内存，交给编译器。</h1>
<p class="hero-sub">内存由编译器在抽象层统一管理。物理内存被编译器整体抽象：分配、布局、转移、释放都在抽象层完成——悬垂、越界、双重释放、数据竞争因此不会发生。</p>
<div class="hero-actions">
<a class="btn btn-primary" href="guide/01_基础/00-quickstart.html">快速开始</a>
<a class="btn btn-ghost" href="download.html">下载安装</a>
</div>
<p class="hero-note">编译期内存安全 · 零运行时开销 · 全平台</p>
</section>

<section class="how">
<h2>语言特色</h2>
<div class="how-grid">
<div class="how-item"><span class="how-no">01</span><h3>没有指针，也没有 unsafe</h3><p>抽象层把物理内存整体封装：没有地址、指针、手动释放，也没有 unsafe；只留下值、数组、Map、结构体、字符串。</p></div>
<div class="how-item"><span class="how-no">02</span><h3>区域 + 句柄</h3><p>对象属于词法作用域的区域（region），离开作用域整段回收（O(1)）；引用用句柄而不是地址，扩容、回收、重排后句柄仍有效。</p></div>
<div class="how-item"><span class="how-no">03</span><h3>内存安全编译期可证</h3><p>越界（S5）、区域安全（S7）、泄漏闭合（S8）都在编译期证明，证不出就拒绝编译；运行时零检查。</p></div>
<div class="how-item"><span class="how-no">04</span><h3>错误与并发显式化</h3><p>错误用 <code>!T</code> 声明、调用必须用 <code>!&gt;</code> 决定去向，没有异常；并发用 <code>scope</code> / <code>spawn</code> / <code>Chan</code> / <code>select</code>，会挂起的调用必须标 <code>!</code>。</p></div>
</div>
</section>

<section class="quicklinks">
<h2>从这里开始</h2>
<div class="grid-links">
<a class="link-card" href="guide/01_基础/00-quickstart.html">快速开始</a>
<a class="link-card" href="guide/02_语法/01-values.html">语法</a>
<a class="link-card" href="guide/04_工具链/01-tooling.html">工具链</a>
<a class="link-card" href="stdlib/00-overview.html">标准库</a>
<a class="link-card" href="download.html">下载与安装</a>
<a class="link-card" href="changelog.html">更新记录</a>
</div>
</section>
