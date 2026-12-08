# Git 仓库瘦身方案总结

## 📊 当前状态

### 仓库大小
- **Git pack 大小**: 618.96 MB
- **工作树大小**: ~8.3 GB（含 7.6GB 编译缓存 + 589MB node_modules）

### 历史中的大文件（>10MB，共约 ~550MB）

#### 1. 编译产物（~450 MB）
| 文件 | 大小 | 状态 |
|------|------|------|
| `cmd/gateway/gateway` | 118.39 MB | ⚠️ 已清理主分支，工作分支仍存在 |
| `llm-gateway-linux-amd64` | 61.40 MB | ❌ 在历史中 |
| `llm-gateway-go-bugfix` | 45.72 MB | ❌ 在历史中 |
| `llm-gateway-go-linux-amd64` | 44.03 MB | ❌ 在历史中 |
| `llm-gateway-go` | 多个版本 83MB | ❌ 在历史中 |
| 其他工具二进制 | ~100 MB | ❌ 在历史中 |

#### 2. 测试数据（~78 MB）
| 文件 | 大小 | 状态 |
|------|------|------|
| `test-reports/k6/02-spike-test.json` | 57.30 MB | ❌ 在历史中 |
| `test-reports/k6/01-api-load.json` | 20.78 MB | ✅ 已从工作树移除 |

#### 3. 其他大文件（~17 MB）
| 文件 | 大小 | 状态 |
|------|------|------|
| `test-image-large.jpg` | 16.59 MB | ❌ 在历史中 |

## 🎯 推荐方案

### 方案选择

**推荐执行方案 A（彻底清理）**，原因：
1. ✅ 预期减少 ~450MB（73% 的 pack 大小）
2. ✅ 避免未来推送失败
3. ✅ 加快克隆和拉取速度
4. ⚠️ 需要团队协调（所有成员重新克隆）

### 执行步骤

#### 准备阶段
```bash
cd /Users/niuer/workspace/ai-native-tools/llm-gateway/llm-gateway-go

# 1. 确认无未提交改动
git status

# 2. 通知团队成员即将进行历史重写

# 3. 记录当前状态
git log --oneline -1 > /tmp/pre-cleanup-head.txt
```

#### 执行清理
```bash
# 执行自动化清理脚本
chmod +x scripts/cleanup-all-large-files.sh
bash scripts/cleanup-all-large-files.sh
```

**脚本会自动完成：**
1. ✅ 创建完整备份
2. ✅ 清理所有编译产物
3. ✅ 清理测试输出文件
4. ✅ 清理大图片
5. ✅ 执行垃圾回收
6. ✅ 恢复远端配置
7. ✅ 生成详细日志

#### 推送更新
```bash
# 验证清理结果
git count-objects -vH

# 强制推送到两个远端
git push origin main --force
git push github main --force
```

#### 团队协调
```
通知所有协作者：

标题：Git 仓库已瘦身，请重新克隆

内容：
1. 仓库已完成历史清理，大小从 620MB 降至 ~170MB
2. 所有成员需要重新克隆仓库
3. 操作步骤：
   - 备份本地未提交的改动（git stash）
   - 删除旧仓库
   - 重新克隆：git clone <repo-url>
   - 恢复改动（git stash pop）
```

## 📝 预期效果

### 清理前后对比
| 项目 | 清理前 | 清理后 | 改善 |
|------|--------|--------|------|
| Pack 大小 | 618.96 MB | ~170 MB | ↓ 73% |
| 克隆时间 | ~5 分钟 | ~1.5 分钟 | ↓ 70% |
| GitHub 推送 | ⚠️ 受限 | ✅ 顺畅 | - |

### .gitignore 状态
当前 `.gitignore` 已完善，覆盖：
- ✅ 所有编译产物（`/llm-gateway*`）
- ✅ 编译缓存（`.build-local/`）
- ✅ Node 依赖（`node_modules/`）
- ✅ 测试产物（`*.test`, `*.out`）

**无需额外修改。**

## ⚠️ 风险与应对

### 主要风险
1. **历史 SHA 变化** - 所有提交 SHA 会重写
   - 应对：通知团队重新克隆
   
2. **分支冲突** - 其他分支会与新历史不兼容
   - 应对：清理前记录活跃分支，清理后重新创建

3. **回滚需求** - 如需回滚
   - 应对：已创建完整备份，可快速恢复

### 回滚方案
```bash
# 如果清理后发现问题
cd /Users/niuer/workspace/ai-native-tools/llm-gateway
rm -rf llm-gateway-go
mv llm-gateway-go.backup-full-cleanup-* llm-gateway-go
cd llm-gateway-go
git push origin main --force
git push github main --force
```

## ✅ 后续维护

### 防止再次膨胀
1. ✅ `.gitignore` 已完善
2. 📋 建议：添加 pre-commit hook 检查大文件
3. 📋 建议：定期运行 `git count-objects -vH` 监控仓库大小

### 建议的 Pre-commit Hook
```bash
#!/bin/bash
# .git/hooks/pre-commit

# 检查暂存区中的大文件（>5MB）
large_files=$(git diff --cached --name-only | xargs -I {} git cat-file -s :{} 2>/dev/null | awk '$1 > 5242880 {print $2}')

if [ -n "$large_files" ]; then
    echo "错误: 检测到大文件（>5MB）："
    echo "$large_files"
    echo "请勿提交编译产物或大型测试文件"
    exit 1
fi
```

## 🚀 执行决策

**是否执行彻底清理？**

□ **是** - 执行 `scripts/cleanup-all-large-files.sh`
□ **否** - 保持现状，接受当前 620MB 大小

**如果选择"是"，请确认：**
- [ ] 已通知团队成员
- [ ] 已记录活跃分支
- [ ] 已确认无紧急推送窗口
- [ ] 准备好协调重新克隆

---

**生成时间**: $(date '+%Y-%m-%d %H:%M:%S')
**备份位置**: 脚本执行后会显示
