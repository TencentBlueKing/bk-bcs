import $i18n from '@/i18n/i18n-setup';

/**
 * vue-i18n 的 t() 返回 TranslateResult（string | LocaleMessages），
 * 本项目使用的 key 均指向叶子文案，结果恒为字符串，这里统一收窄
 *
 * 函数名保持单个 t，是为了让 scripts/vue-i18n-extract.js 的正则
 * （匹配 t 紧跟引号字符串的调用）能识别静态词条，避免未使用词条被清理
 */
export default function t(key: string, values?: Record<string, unknown>): string {
  return String($i18n.t(key, values));
}
