import type { SummaryProgress } from '@/api/historySummary'

export function summaryStage(p?: SummaryProgress) {
  switch (p?.stage) {
    case 'accepted':
      return '正在准备问答'
    case 'analyzing':
      return p.total > 1 ? '正在整理第 ' + (p.completed + 1) + ' / ' + (p.total - 1) + ' 段问答' : '正在生成报告'
    case 'merging':
      return '正在合并各段，生成最终报告'
    case 'saving':
      return '正在保存报告'
    default:
      return '后台处理中'
  }
}

export function summaryFailure(p?: SummaryProgress) {
  if (!p) return '未能生成报告，请检查结算密钥和使用记录。'
  let stage = '生成报告'
  if (p.stage === 'accepted') stage = '准备问答'
  if (p.stage === 'analyzing' && p.total > 1) stage = '整理第 ' + (p.completed + 1) + ' 段问答'
  if (p.stage === 'merging') stage = '合并报告'
  if (p.stage === 'saving') stage = '保存报告'
  switch (p.failure) {
    case 'timeout':
      return stage + '时超时。' + (p.stage === 'saving' ? '请稍后再试。' : '建议缩短日期范围或降低推理强度。')
    case 'access':
      return stage + '时请求被拒绝，请检查结算密钥、可用额度和模型权限。'
    case 'billing':
      return stage + '时无法结算，请检查余额和密钥额度。'
    case 'rate_limit':
      return stage + '时触发请求限制，请稍后再试。'
    case 'size':
      return '汇总内容过长，请减少密钥或缩短日期范围。'
    case 'invalid_output':
      return stage + '时模型返回的内容未通过校验，无法生成有效报告。'
    case 'storage':
      return '模型已返回结果，但报告保存失败。请稍后再试。'
    case 'interrupted':
      return stage + '时任务中断，请核对使用记录。'
    case 'model':
      return stage + '时模型请求失败，请稍后再试或更换模型。'
    default:
      return stage + '时发生异常，请稍后再试。'
  }
}
