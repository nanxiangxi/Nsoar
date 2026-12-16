---
title: Nsoar
layout: home
---

<section class="hero">
<img class="hero-logo" src="../logo.svg" alt="Nsoar" width="112" height="112">
<h1 class="hero-title">Leave memory to the compiler.</h1>
<p class="hero-sub">Memory is managed uniformly by the compiler in the abstraction layer. Physical memory is abstracted as a whole: allocation, layout, transfer and release all happen in the abstraction layer — so dangling pointers, out-of-bounds access, double free and data races cannot happen.</p>
<div class="hero-actions">
<a class="btn btn-primary" href="guide/00-quickstart.html">Quick start</a>
<a class="btn btn-ghost" href="download.html">Download</a>
</div>
<p class="hero-note">compile-time memory safety · zero runtime overhead · all platforms</p>
</section>

<section class="how">
<h2>Language features</h2>
<div class="how-grid">
<div class="how-item"><span class="how-no">01</span><h3>No pointers, no unsafe</h3><p>The abstraction layer wraps physical memory whole: no addresses, no pointers, no manual free and no unsafe — only values, arrays, maps, structs and strings.</p></div>
<div class="how-item"><span class="how-no">02</span><h3>Regions + handles</h3><p>Objects belong to the region of their lexical scope and are freed as a block when it ends (O(1)); references are handles, not addresses, and stay valid after growth, reclamation or relocation.</p></div>
<div class="how-item"><span class="how-no">03</span><h3>Memory safety proved at compile time</h3><p>Bounds (S5), region safety (S7) and leak closure (S8) are proved at compile time; if it cannot be proved, compilation is rejected. Zero runtime checks.</p></div>
<div class="how-item"><span class="how-no">04</span><h3>Errors and concurrency made explicit</h3><p>Errors are declared as <code>!T</code> and handled with <code>!&gt;</code>, no exceptions; concurrency uses <code>scope</code> / <code>spawn</code> / <code>Chan</code> / <code>select</code>, and every suspend point is marked with <code>!</code>.</p></div>
</div>
</section>

<section class="quicklinks">
<h2>Get started</h2>
<div class="grid-links">
<a class="link-card" href="guide/00-quickstart.html">Quick start</a>
<a class="link-card" href="download.html">Download</a>
<a class="link-card" href="changelog.html">Changelog</a>
</div>
</section>
