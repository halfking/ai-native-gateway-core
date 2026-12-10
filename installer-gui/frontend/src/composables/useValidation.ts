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
    const re = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
    return re.test(email);
  };

  const validatePath = (path: string): boolean => {
    return path.length > 0;
  };

  const validatePort = (port: number): boolean => {
    return port > 0 && port <= 65535;
  };

  return {
    validatePassword,
    getPasswordStrength,
    validateEmail,
    validatePath,
    validatePort,
  };
}
