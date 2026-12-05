// LLM Gateway 安装器 JavaScript

let currentStep = 0;
let config = {
    mode: 'lite',
    installPath: 'C:\\Program Files\\LLM Gateway',
    port: '8781',
    adminUser: 'admin',
    adminPass: '',
    dataDir: 'C:\\ProgramData\\LLM Gateway\\data',
    autoStart: true
};

// 初始化
document.addEventListener('DOMContentLoaded', function() {
    console.log('安装器已加载');
    showStep(0);
    
    // 绑定模式选择
    document.querySelectorAll('input[name="mode"]').forEach(radio => {
        radio.addEventListener('change', function() {
            document.querySelectorAll('.mode-option').forEach(opt => {
                opt.classList.remove('selected');
            });
            this.closest('.mode-option').classList.add('selected');
            config.mode = this.value;
        });
    });
    
    // 绑定密码强度检测
    const passInput = document.getElementById('adminPass');
    if (passInput) {
        passInput.addEventListener('input', updatePasswordStrength);
    }
    
    // 绑定表单输入
    bindFormInputs();
});

// 显示指定步骤
function showStep(step) {
    document.querySelectorAll('.step').forEach((el, index) => {
        el.classList.toggle('active', index === step);
    });
    currentStep = step;
}

// 下一步
function nextStep() {
    if (currentStep === 2) {
        // 配置步骤，先验证
        if (!validateConfig()) {
            return;
        }
        // 更新确认页面
        updateConfirmPage();
    }
    
    if (currentStep < 5) {
        showStep(currentStep + 1);
    }
}

// 上一步
function prevStep() {
    if (currentStep > 0) {
        showStep(currentStep - 1);
    }
}

// 绑定表单输入
function bindFormInputs() {
    const inputs = {
        'installPath': 'installPath',
        'port': 'port',
        'adminUser': 'adminUser',
        'adminPass': 'adminPass',
        'dataDir': 'dataDir',
        'autoStart': 'autoStart'
    };
    
    for (const [id, key] of Object.entries(inputs)) {
        const el = document.getElementById(id);
        if (el) {
            if (el.type === 'checkbox') {
                el.addEventListener('change', () => {
                    config[key] = el.checked;
                });
            } else {
                el.addEventListener('input', () => {
                    config[key] = el.value;
                });
            }
        }
    }
}

// 验证配置
function validateConfig() {
    const errors = [];
    
    if (!config.installPath) {
        errors.push('请输入安装路径');
    }
    
    if (!config.port || config.port < 1024 || config.port > 65535) {
        errors.push('端口号必须在 1024-65535 之间');
    }
    
    if (!config.adminUser) {
        errors.push('请输入管理员用户名');
    }
    
    if (!config.adminPass) {
        errors.push('请输入管理员密码');
    } else if (config.adminPass.length < 8) {
        errors.push('密码长度至少 8 位');
    }
    
    if (errors.length > 0) {
        alert(errors.join('\n'));
        return false;
    }
    
    return true;
}

// 更新密码强度
function updatePasswordStrength() {
    const pass = document.getElementById('adminPass').value;
    const strengthBar = document.querySelector('.strength-bar');
    const strengthText = document.querySelector('.strength-text');
    
    let strength = 0;
    if (pass.length >= 8) strength += 25;
    if (pass.length >= 12) strength += 25;
    if (/[a-z]/.test(pass) && /[A-Z]/.test(pass)) strength += 25;
    if (/\d/.test(pass)) strength += 15;
    if (/[^a-zA-Z0-9]/.test(pass)) strength += 10;
    
    strengthBar.style.setProperty('--strength', strength + '%');
    
    if (strength < 40) {
        strengthText.textContent = '弱';
        strengthText.style.color = '#FF0000';
    } else if (strength < 70) {
        strengthText.textContent = '中等';
        strengthText.style.color = '#FFA500';
    } else {
        strengthText.textContent = '强';
        strengthText.style.color = '#00FF00';
    }
}

// 更新确认页面
function updateConfirmPage() {
    document.getElementById('confirm-mode').textContent = 
        config.mode === 'lite' ? 'Lite 模式' : 'Full 模式';
    document.getElementById('confirm-path').textContent = config.installPath;
    document.getElementById('confirm-port').textContent = config.port;
    document.getElementById('confirm-user').textContent = config.adminUser;
    document.getElementById('confirm-data').textContent = config.dataDir;
    document.getElementById('confirm-disk').textContent = 
        config.mode === 'lite' ? '~500 MB' : '~5 GB';
}

// 开始安装
function startInstall() {
    showStep(4); // 进度页面
    
    // 如果有 Wails 绑定，调用后端
    if (window.go && window.go.main && window.go.main.App) {
        performWailsInstall();
    } else {
        // 模拟安装（开发模式）
        performMockInstall();
    }
}

// Wails 安装（生产模式）
async function performWailsInstall() {
    try {
        const result = await window.go.main.App.Install(config);
        
        if (result.success) {
            updateProgress(100);
            setTimeout(() => {
                updateResultPage();
                showStep(5); // 完成页面
            }, 500);
        } else {
            alert('安装失败：' + result.error);
        }
    } catch (error) {
        alert('安装过程中出错：' + error.message);
    }
}

// 模拟安装（开发/演示模式）
function performMockInstall() {
    const steps = [
        '创建目录结构',
        '复制二进制文件',
        '生成配置文件',
        '初始化 SQLite 数据库',
        '应用数据库迁移',
        '创建管理员账号',
        '安装系统服务',
        '启动服务'
    ];
    
    let currentInstallStep = 0;
    
    const interval = setInterval(() => {
        if (currentInstallStep < steps.length) {
            updateProgress((currentInstallStep + 1) / steps.length * 100);
            updateInstallStep(currentInstallStep, steps[currentInstallStep]);
            currentInstallStep++;
        } else {
            clearInterval(interval);
            setTimeout(() => {
                updateResultPage();
                showStep(5); // 完成页面
            }, 500);
        }
    }, 1000);
}

// 更新进度
function updateProgress(percent) {
    document.getElementById('progress-fill').style.width = percent + '%';
    document.getElementById('progress-text').textContent = Math.round(percent) + '%';
}

// 更新安装步骤
function updateInstallStep(index, message) {
    document.getElementById('current-step').textContent = message + '...';
    
    // 更新步骤状态
    const stepEl = document.getElementById('install-step-' + (index + 1));
    if (stepEl) {
        stepEl.classList.remove('pending');
        stepEl.classList.add('active');
        stepEl.querySelector('.step-icon').textContent = '⏳';
        
        setTimeout(() => {
            stepEl.classList.remove('active');
            stepEl.classList.add('completed');
            stepEl.querySelector('.step-icon').textContent = '✓';
        }, 800);
    }
}

// 更新结果页面
function updateResultPage() {
    document.getElementById('result-url').textContent = 
        'http://localhost:' + config.port;
    document.getElementById('result-user').textContent = config.adminUser;
    document.getElementById('result-path').textContent = config.installPath;
}

// 打开浏览器
function openBrowser() {
    const url = 'http://localhost:' + config.port;
    
    if (window.go && window.go.main && window.go.main.App) {
        // Wails 环境
        window.runtime.BrowserOpenURL(url);
    } else {
        // 开发环境
        window.open(url, '_blank');
    }
}

// 完成
function finish() {
    if (window.go && window.go.main && window.go.main.App) {
        window.runtime.Quit();
    } else {
        alert('安装完成！请手动关闭此窗口。');
    }
}
