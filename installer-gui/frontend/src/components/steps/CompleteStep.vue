<template>
  <div class="complete-step">
    <div class="step-header">
      <h2 class="step-title">安装完成！</h2>
      <p class="step-description">
        LLM Gateway 已成功安装，现在可以开始使用
      </p>
    </div>

    <div class="step-content">
      <div class="complete-content">
 <!-- Success Icon -->
        <div class="success-icon">🎉</div>

        <!-- Summary -->
 <div class="summary-section">
   <h3 class="summary-title">安装摘要</h3>
   <div class="summary-info">
     <div class="info-row">
       <span class="label">安装模式：</span>
<span class="value">{{ config.mode === 'lite' ? 'Lite（轻量级）' : 'Full（企业级）' }}</span>
     </div>
     <div class="info-row">
       <span class="label">安装路径：</span>
       <span class="value">{{ config.installPath }}</span>
     </div>
     <div class="info-row">
<span class="label">访问端口：</span>
       <span class="value">{{ config.port }}</span>
     </div>
     <div class="info-row">
       <span class="label">管理员邮箱：</span>
       <span class="value">{{ config.adminEmail }}</span>
     </div>
   </div>
 </div>

        <!-- Access Info -->
        <div class="access-section">
   <h3 class="access-title">访问地址</h3>
   <div class="access-url">
     <span class="label">Web 管理界面：</span>
     <div class="url-display">
       <code>http://localhost:{{ config.port }}</code>
       <button class="btn-copy" @click="copyToClipboard">
  复制
       </button>
     </div>
   </div>
        </div>

        <!-- Admin Credentials -->
        <div class="credentials-section">
   <h3 class="cred-title">管理员凭证</h3>
   <div class="credential-info">
     <div class="cred-row">
       <span class="label">邮箱：</span>
<span class="value">{{ config.adminEmail }}</span>
     </div>
     <div class="cred-row">
<span class="label">初始密码：</span>
       <span class="value">{{ showPassword ? config.adminPassword : '••••••••' }}</span>
       <button class="btn-toggle" @click="showPassword = !showPassword">
  {{ showPassword ? '隐藏' : '显示' }}
       </button>
     </div>
   </div>
   <div class="credential-warning">
     <strong>⚠️ 重要：</strong>
     <p>首次登录后请立即修改密码。请妥善保管管理员凭证，不要分享给他人。</p>
   </div>
        </div>

        <!-- Next Steps -->
        <div class="next-steps-section">
   <h3 class="steps-title">后续步骤</h3>
   <ol class="steps-list">
     <li>
       <strong>首次登录</strong>
       <p>使用上述管理员凭证登录 Web 管理界面</p>
     </li>
     <li>
       <strong>修改默认密码</strong>
       <p>登录后立即前往个人设置修改密码</p>
     </li>
     <li>
       <strong>配置网关</strong>
       <p>根据需要配置 LLM 模型和安全策略</p>
     </li>
     <li>
       <strong>集成应用</strong>
       <p>查阅文档并集成到你的应用程序中</p>
     </li>
   </ol>
        </div>

 <!-- Info Box -->
 <div class="info-box">
   <strong>📚 获取帮助</strong>
   <p>如需帮助，请访问我们的文档：</p>
   <ul>
     <li><a href="https://docs.example.com" target="_blank">官方文档</a></li>
     <li><a href="https://github.com/example/llm-gateway" target="_blank">GitHub 仓库</a></li>
     <li><a href="https://support.example.com" target="_blank">技术支持</a></li>
   </ul>
        </div>
      </div>
    </div>

    <div class="step-footer">
      <div class="footer-buttons">
 <button class="btn btn-secondary" @click="openWebUI">
   打开 Web 界面
 </button>
 <button class="btn btn-secondary" @click="openDocs">
   查看文档
 </button>
 <button class="btn btn-primary" @click="finishInstaller">
   完成
 </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed } from 'vue';
import { useInstallerStore } from '@/stores/installer';

const store = useInstallerStore();

const config = computed(() => store.config);
const showPassword = ref<boolean>(false);

const copyToClipboard = (): void => {
  const text = `http://localhost:${config.value.port}`;
  navigator.clipboard.writeText(text);
  // Show toast message
  alert('链接已复制到剪贴板');
};

const openWebUI = (): void => {
  const url = `http://localhost:${config.value.port}`;
  window.open(url, '_blank');
};

const openDocs = (): void => {
  window.open('https://docs.example.com', '_blank');
};

const finishInstaller = (): void => {
  // In a real app, this would close the installer window
  store.resetState();
  window.close();
};
</script>

<style scoped>
.complete-step {
  display: flex;
  flex-direction: column;
  height: 100%;
  gap: var(--spacing-lg);
}

.step-header {
  padding-bottom: var(--spacing-md);
  border-bottom: 1px solid var(--color-border);
}

.step-title {
  margin: 0;
  font-size: var(--font-size-2xl);
  font-weight: 700;
  margin-bottom: var(--spacing-sm);
}

.step-description {
  margin: 0;
  color: var(--color-text-light);
  font-size: var(--font-size-base);
}

.step-content {
  flex: 1;
  overflow-y: auto;
  padding: var(--spacing-lg) 0;
}

.complete-content {
  max-width: 600px;
  margin: 0 auto;
}

.success-icon {
  text-align: center;
  font-size: 80px;
  margin-bottom: var(--spacing-lg);
  animation: bounce 0.6s ease-out;
}

.summary-section,
.access-section,
.credentials-section,
.next-steps-section {
  margin-bottom: var(--spacing-2xl);
}

.summary-title,
.access-title,
.cred-title,
.steps-title {
  margin: 0 0 var(--spacing-md) 0;
  font-size: var(--font-size-lg);
  font-weight: 600;
  color: var(--color-text-dark);
  padding-bottom: var(--spacing-sm);
  border-bottom: 2px solid var(--color-primary);
}

.summary-info,
.credential-info {
  background-color: var(--color-bg-gray);
  border-radius: var(--border-radius);
  padding: var(--spacing-md);
}

.info-row,
.cred-row {
  display: flex;
  align-items: center;
  margin-bottom: var(--spacing-sm);
  font-size: var(--font-size-sm);
}

.info-row:last-child,
.cred-row:last-child {
  margin-bottom: 0;
}

.label {
  font-weight: 600;
  color: var(--color-text-dark);
  min-width: 100px;
}

.value {
  color: var(--color-text-light);
  word-break: break-all;
  flex: 1;
}

.access-url {
  background-color: var(--color-bg-gray);
  border-radius: var(--border-radius);
  padding: var(--spacing-md);
}

.url-display {
  display: flex;
  align-items: center;
  gap: var(--spacing-sm);
  margin-top: var(--spacing-sm);
}

code {
  flex: 1;
  background-color: var(--color-bg-light);
  border: 1px solid var(--color-border);
  padding: var(--spacing-sm);
  border-radius: 4px;
  color: var(--color-primary);
  font-family: 'Courier New', monospace;
  word-break: break-all;
  font-size: var(--font-size-sm);
}

.btn-copy {
  padding: 8px 12px;
  background-color: var(--color-primary);
  color: white;
  border: none;
  border-radius: 4px;
  cursor: pointer;
  font-size: var(--font-size-sm);
  font-weight: 600;
  transition: var(--transition);
  white-space: nowrap;
}

.btn-copy:hover {
  background-color: #1E3A8A;
}

.btn-toggle {
  padding: 4px 8px;
  background-color: transparent;
  border: 1px solid var(--color-border);
  border-radius: 4px;
  cursor: pointer;
  font-size: var(--font-size-sm);
  transition: var(--transition);
  white-space: nowrap;
}

.btn-toggle:hover {
  background-color: var(--color-bg-gray);
}

.credential-warning {
  margin-top: var(--spacing-md);
  padding: var(--spacing-md);
  background-color: rgba(217, 119, 6, 0.1);
  border: 1px solid rgba(217, 119, 6, 0.3);
  border-radius: var(--border-radius);
  color: #B45309;
  font-size: var(--font-size-sm);
}

.credential-warning strong {
  display: block;
  margin-bottom: var(--spacing-xs);
}

.credential-warning p {
  margin: 0;
  line-height: 1.5;
}

.steps-list {
  margin: 0;
  padding-left: var(--spacing-lg);
  list-style: decimal;
}

.steps-list li {
  margin-bottom: var(--spacing-md);
  color: var(--color-text-light);
}

.steps-list li strong {
  display: block;
  color: var(--color-text-dark);
  margin-bottom: var(--spacing-xs);
}

.steps-list p {
  margin: 0;
  font-size: var(--font-size-sm);
}

.info-box {
  background-color: rgba(96, 165, 250, 0.1);
  border: 1px solid rgba(96, 165, 250, 0.3);
  border-radius: var(--border-radius);
  padding: var(--spacing-md);
  color: #1E40AF;
  font-size: var(--font-size-sm);
}

.info-box strong {
  display: block;
  margin-bottom: var(--spacing-sm);
}

.info-box ul {
  margin: 0;
  padding-left: var(--spacing-lg);
  list-style: disc;
}

.info-box li {
  margin-bottom: var(--spacing-xs);
}

.info-box a {
  color: inherit;
  text-decoration: underline;
}

.step-footer {
  padding-top: var(--spacing-md);
  border-top: 1px solid var(--color-border);
}

.footer-buttons {
  display: flex;
  justify-content: flex-end;
  align-items: center;
  gap: var(--spacing-md);
}

.btn {
  padding: 12px 24px;
  font-size: var(--font-size-base);
  font-weight: 600;
  border: none;
  border-radius: var(--border-radius);
  cursor: pointer;
  transition: var(--transition);
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--spacing-sm);
}

.btn-primary {
  background-color: var(--color-primary);
  color: white;
}

.btn-primary:hover {
  background-color: #1E3A8A;
  transform: translateY(-2px);
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.15);
}

.btn-secondary {
  background-color: var(--color-bg-gray);
  color: var(--color-text-dark);
  border: 1px solid var(--color-border);
}

.btn-secondary:hover {
  background-color: var(--color-border);
}

@keyframes bounce {
  0% {
    opacity: 0;
    transform: scale(0.5);
  }
  70% {
    opacity: 1;
    transform: scale(1.05);
  }
  100% {
    transform: scale(1);
  }
}

@media (max-width: 768px) {
  .complete-content {
    max-width: 100%;
  }

  .footer-buttons {
    flex-wrap: wrap;
    justify-content: center;
  }

  .btn {
    padding: 10px 16px;
    font-size: var(--font-size-sm);
  }

  .success-icon {
    font-size: 60px;
  }
}
</style>
