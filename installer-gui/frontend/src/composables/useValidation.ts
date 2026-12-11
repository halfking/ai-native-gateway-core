export function useValidation() {
  const validatePassword = (password: string): { valid: boolean; errors: string[] } => {
    const errors: string[] = [];

    if (password.length < 8) {
      errors.push('密码长度至少 8 个字符');
    }

    if (!/[a-z]/.test(password) || !/[A-Z]/.test(password)) {
      errors.push('密码必须包含大小写字母');
    }

    if (!/\d/.test(password)) {
      errors.push('密码必须包含数字');
    }

    if (!/[!@#$%^&*()_+\-=[\]{};':"\\|,.<>/?]/.test(password)) {
      errors.push('密码应包含特殊字符以提高安全性');
    }

    return {
      valid: errors.length === 0 || (errors.length === 1 && errors[0].includes('特殊字符')),
      errors,
    };
  };

  const getPasswordStrength = (password: string): 'weak' | 'medium' | 'strong' => {
    let strength = 0;

    if (password.length >= 8) strength += 25;
    if (password.length >= 12) strength += 15;
    if (password.length >= 16) strength += 10;

    if (/[a-z]/.test(password) && /[A-Z]/.test(password)) strength += 25;
    if (/\d/.test(password)) strength += 15;
    if (/[!@#$%^&*()_+\-=[\]{};':"\\|,.<>/?]/.test(password)) strength += 10;

    if (strength >= 60) return 'strong';
    if (strength >= 35) return 'medium';
    return 'weak';
  };

  const validateEmail = (email: string): boolean => {
    const emailRegex = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
    return emailRegex.test(email);
  };

  const validatePort = (port: string | number): boolean => {
    const portNum = typeof port === 'string' ? parseInt(port, 10) : port;
    return !isNaN(portNum) && portNum >= 1 && portNum <= 65535;
  };

  const validatePath = (path: string): boolean => {
    if (!path || path.trim().length === 0) return false;

    // 基本路径验证：不允许包含特殊字符（除了路径分隔符和常见字符）
    const invalidChars = /[<>"|?*]/;
    return !invalidChars.test(path);
  };

  const validateDatabaseConnection = (config: {
    host: string;
    port: number;
    database: string;
    username: string;
    password: string;
  }): { valid: boolean; errors: string[] } => {
    const errors: string[] = [];

    if (!config.host || config.host.trim().length === 0) {
      errors.push('数据库主机地址不能为空');
    }

    if (!validatePort(config.port)) {
      errors.push('数据库端口号无效（1-65535）');
    }

    if (!config.database || config.database.trim().length === 0) {
      errors.push('数据库名称不能为空');
    }

    if (!config.username || config.username.trim().length === 0) {
      errors.push('数据库用户名不能为空');
    }

    if (!config.password || config.password.trim().length === 0) {
      errors.push('数据库密码不能为空');
    }

    return {
      valid: errors.length === 0,
      errors,
    };
  };

  return {
    validatePassword,
    getPasswordStrength,
    validateEmail,
    validatePort,
    validatePath,
    validateDatabaseConnection,
  };
}
