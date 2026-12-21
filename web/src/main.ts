import { createApp } from 'vue'
import ElementPlus from 'element-plus'
import App from './App.vue'
import { router } from './router'
import { i18n } from './i18n'
import './style.css'
import 'element-plus/dist/index.css'
// EP 组件暗色变量（html.dark 门控）。styles/element-dark.css 对 --el-* 的应用
// 令牌映射依赖本文件中的先后顺序（同特异性后者胜出）。
import 'element-plus/theme-chalk/dark/css-vars.css'
import './styles/element-dark.css'
// 2026-12-21 配色审计 T-06：EP 语义色（success/warning/danger/info/placeholder）
// 映射到应用 --kx-* 令牌，**亮暗两套主题都做**。
// ★ 放在 element-dark.css 之后：primary 一族在暗色仍由 element-dark.css 的
//   html.dark[data-theme='dark']（更高特异性）压住；本文件负责其余语义色与亮色侧。
import './styles/element-semantic.css'
import './styles/pill-chip.css'
import './styles/confirm-dialog.css'
import './styles/responsive-base.css'
// 2026-10-04 Hyper 移动端壳层（docs/UI规范/00 §5.2）。放在 responsive-base 之后：
// 它的规则更具体（compact 档内分支），需要后加载才能覆盖兜底。
import './styles/hyper.css'
import './styles/foldable.css'
import { initErrorReporter, createVueErrorHandler } from './utils/errorReporter'
// IA preview boot（与 theme 同构：模块加载即 detect + data-ia / localStorage）
import './composables/useIaPreview'

// 初始化全局错误上报
initErrorReporter()

const app = createApp(App)

// 配置 Vue 错误处理器
app.config.errorHandler = createVueErrorHandler()

app.use(ElementPlus).use(router).use(i18n).mount('#app')
