package com.nsoar.ide.module;

import org.junit.jupiter.api.Test;

import java.util.List;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * 清单规则测试：逐条对应编译器 modfile.go / lockfile.go / version.go / filter.go。
 */
class NsoarManifestRulesTest {

    private static List<NsoarManifestRules.Problem> mod(String text) {
        return NsoarManifestRules.validate(text, "nsoar.mod");
    }

    private static List<NsoarManifestRules.Problem> lock(String text) {
        return NsoarManifestRules.validate(text, "nsoar.lock");
    }

    // ------------------------------------------------------------------ 合法样例

    @Test
    void validModHasNoProblems() {
        String text = "name = \"webapp\"\n"
                + "version = \"1.0.0\"\n"
                + "nsoar = \"1.0\"\n"
                + "\n"
                + "[dependencies]\n"
                + "\"github.com/user/pkg\" = \"^1.2.0\"\n"
                + "\"network/http\" = \"1.0\"\n"
                + "\n"
                + "[replacements]\n"
                + "\"old/module\" = \"new/module@v2.0.0\"\n"
                + "\n"
                + "[excludes]\n"
                + "\"testdata/**\"\n"
                + "\"*.tmp\"\n";
        assertTrue(mod(text).isEmpty(), mod(text).toString());
    }

    @Test
    void validLockHasNoProblems() {
        String text = "# nsoar.lock - 自动生成，请勿手动编辑\n"
                + "lock_version = 1\n"
                + "\n"
                + "[[packages]]\n"
                + "name = \"fmt\"\n"
                + "version = \"1.0.0\"\n"
                + "source = \"stdlib\"\n"
                + "checksum = \"sha256:abc\"\n"
                + "\n"
                + "[[packages]]\n"
                + "name = \"github.com/user/pkg\"\n"
                + "version = \"1.2.0\"\n"
                + "source = \"local\"\n"
                + "checksum = \"sha256:def\"\n";
        assertTrue(lock(text).isEmpty(), lock(text).toString());
    }

    @Test
    void realProjectModAndLockAreValid() {
        String modText = "name = \"webapp\"\nversion = \"1.0.0\"\nnsoar = \"1.0\"\n";
        assertTrue(mod(modText).isEmpty());
        String lockText = "lock_version = 1\n\n[[packages]]\nname = \"fmt\"\nversion = \"1.0.0\"\nsource = \"stdlib\"\n";
        assertTrue(lock(lockText).isEmpty());
    }

    // ------------------------------------------------------------------ mod 错误

    @Test
    void unknownTopLevelKeyReported() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\nauthor = \"me\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("未知的顶层字段 'author'")), p.toString());
    }

    @Test
    void duplicateNameReported() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\nname = \"b\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("重复的字段 'name'")), p.toString());
    }

    @Test
    void missingNameReported() {
        List<NsoarManifestRules.Problem> p = mod("version = \"1.0.0\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("缺少必需字段 name")), p.toString());
    }

    @Test
    void uppercaseModuleNameRejected() {
        List<NsoarManifestRules.Problem> p = mod("name = \"WebApp\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("必须全小写")), p.toString());
    }

    @Test
    void invalidVersionReported() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\nversion = \"1.2.3.4\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("非法 version")), p.toString());
    }

    @Test
    void unknownSectionReported() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\n[tools]\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("未知的段 [tools]")), p.toString());
    }

    @Test
    void relativeDependencyRejected() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\n[dependencies]\n\"./local\" = \"1.0\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("禁止相对路径")), p.toString());
    }

    @Test
    void missingDependencyConstraintReported() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\n[dependencies]\n\"x/y\" = \"\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("缺少版本约束")), p.toString());
    }

    @Test
    void invalidConstraintReported() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\n[dependencies]\n\"x/y\" = \">=1.0\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("非法版本约束")), p.toString());
    }

    @Test
    void excludesKeyValueRejected() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\n[excludes]\n\"a\" = \"b\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("不支持 key = value")), p.toString());
    }

    @Test
    void replacementWithoutVersionReported() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\n[replacements]\n\"a/b\" = \"c/d@\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("缺少版本")), p.toString());
    }

    @Test
    void unparseableLineReported() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\nthis is not kv\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("无法解析的行")), p.toString());
    }

    @Test
    void tableHeaderInModRejected() {
        List<NsoarManifestRules.Problem> p = mod("name = \"a\"\n[[packages]]\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("nsoar.mod 不支持表头")), p.toString());
    }

    // ------------------------------------------------------------------ lock 错误

    @Test
    void lockUnknownTableReported() {
        List<NsoarManifestRules.Problem> p = lock("lock_version = 1\n[[deps]]\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("未知的表")), p.toString());
    }

    @Test
    void lockSectionRejected() {
        List<NsoarManifestRules.Problem> p = lock("lock_version = 1\n[dependencies]\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("不支持段")), p.toString());
    }

    @Test
    void lockUnsupportedVersionReported() {
        List<NsoarManifestRules.Problem> p = lock("lock_version = 2\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("不支持的 lock_version")), p.toString());
    }

    @Test
    void lockMissingVersionReported() {
        List<NsoarManifestRules.Problem> p = lock("[[packages]]\nname = \"fmt\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("缺少 version")), p.toString());
    }

    @Test
    void lockBadSourceReported() {
        List<NsoarManifestRules.Problem> p = lock("lock_version = 1\n[[packages]]\nname = \"fmt\"\nversion = \"1.0.0\"\nsource = \"registry2\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("非法")), p.toString());
    }

    @Test
    void lockUnknownPackageFieldReported() {
        List<NsoarManifestRules.Problem> p = lock("lock_version = 1\n[[packages]]\nname = \"fmt\"\nfoo = \"x\"\n");
        assertTrue(p.stream().anyMatch(x -> x.message.contains("未知字段 'foo'")), p.toString());
    }

    // ------------------------------------------------------------------ 解析工具

    @Test
    void stripCommentIsQuoteAware() {
        assertEquals("name = \"a#b\" ", NsoarManifestRules.stripComment("name = \"a#b\" # real"));
        assertEquals("", NsoarManifestRules.stripComment("# whole line"));
        assertEquals("x = \"//not\" ", NsoarManifestRules.stripComment("x = \"//not\" // real"));
    }

    @Test
    void unquoteHandlesEscapes() {
        assertEquals("a\"b", NsoarManifestRules.unquote("\"a\\\"b\""));
        assertEquals("a\\b", NsoarManifestRules.unquote("\"a\\\\b\""));
        assertEquals("plain", NsoarManifestRules.unquote("plain"));
    }

    @Test
    void versionParsing() {
        assertNotNull(NsoarManifestRules.parseVersion("1.2.3"));
        assertNotNull(NsoarManifestRules.parseVersion("v1.2"));
        assertNotNull(NsoarManifestRules.parseVersion("1.2.3-beta.1"));
        assertNull(NsoarManifestRules.parseVersion("1.2.3.4"));
        assertNull(NsoarManifestRules.parseVersion("1.x"));
        assertNull(NsoarManifestRules.parseVersion(""));
    }

    @Test
    void constraintParsing() {
        assertTrue(NsoarManifestRules.isValidConstraint("1.0"));
        assertTrue(NsoarManifestRules.isValidConstraint("^1.2.0"));
        assertTrue(NsoarManifestRules.isValidConstraint("~1.2"));
        assertTrue(NsoarManifestRules.isValidConstraint("latest"));
        assertFalse(NsoarManifestRules.isValidConstraint(">=1.0"));
        assertFalse(NsoarManifestRules.isValidConstraint("*"));
    }

    @Test
    void moduleNameRules() {
        assertNull(NsoarManifestRules.validateModuleName("webapp"));
        assertNull(NsoarManifestRules.validateModuleName("my_app-1.0"));
        assertNotNull(NsoarManifestRules.validateModuleName("WebApp"));
        assertNotNull(NsoarManifestRules.validateModuleName("a/b"));
        assertNotNull(NsoarManifestRules.validateModuleName("1app"));
        assertNotNull(NsoarManifestRules.validateModuleName(""));
    }

    @Test
    void importPathRules() {
        assertNull(NsoarManifestRules.validateImportPath("github.com/user/pkg"));
        assertNotNull(NsoarManifestRules.validateImportPath("./x"));
        assertNotNull(NsoarManifestRules.validateImportPath("/x"));
        assertNotNull(NsoarManifestRules.validateImportPath("a//b"));
        assertNotNull(NsoarManifestRules.validateImportPath("a\\b"));
    }

    // ------------------------------------------------------------------ //build:

    @Test
    void buildExprValidation() {
        assertNull(NsoarManifestRules.validateBuildExpr("linux"));
        assertNull(NsoarManifestRules.validateBuildExpr("linux && amd64"));
        assertNull(NsoarManifestRules.validateBuildExpr("!windows"));
        assertNull(NsoarManifestRules.validateBuildExpr("(linux || darwin) && amd64"));
        assertNull(NsoarManifestRules.validateBuildExpr("unix"));
        assertNotNull(NsoarManifestRules.validateBuildExpr("Linux"));
        assertNotNull(NsoarManifestRules.validateBuildExpr("plan9"));
        assertNotNull(NsoarManifestRules.validateBuildExpr("linux &&"));
        assertNotNull(NsoarManifestRules.validateBuildExpr("(linux"));
        assertNotNull(NsoarManifestRules.validateBuildExpr("linux amd64"));
        assertNotNull(NsoarManifestRules.validateBuildExpr(""));
    }

    @Test
    void fileBuildTagsStopAtPackage() {
        String text = "// 普通注释\n//build: linux\n//build: amd64\npackage a\n//build: windows\n";
        List<String> tags = NsoarManifestRules.fileBuildTags(text);
        assertEquals(List.of("linux", "amd64"), tags);
    }

    @Test
    void isLockFileByExactName() {
        assertTrue(NsoarManifestRules.isLockFile("nsoar.lock"));
        assertFalse(NsoarManifestRules.isLockFile("nsoar.mod"));
        assertFalse(NsoarManifestRules.isLockFile("other.lock"));
    }
}
