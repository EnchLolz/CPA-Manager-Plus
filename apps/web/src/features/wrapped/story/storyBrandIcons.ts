import cpampSymbolColor from '@/assets/brand/cpamp-symbol-color.svg';
import iconAiderDark from '@/assets/icons/aider-dark.svg';
import iconAistudioDark from '@/assets/icons/aistudio-dark.svg';
import iconAmp from '@/assets/icons/amp.svg';
import iconAnthropicDark from '@/assets/icons/anthropic-dark.svg';
import iconAntigravity from '@/assets/icons/antigravity.svg';
import iconAzure from '@/assets/icons/azure.svg';
import iconBaichuan from '@/assets/icons/baichuan.svg';
import iconBaidu from '@/assets/icons/baidu.svg';
import iconBedrock from '@/assets/icons/bedrock.svg';
import iconCerebras from '@/assets/icons/cerebras.svg';
import iconCherryStudio from '@/assets/icons/cherry-studio.svg';
import iconClaude from '@/assets/icons/claude.svg';
import iconClaudecode from '@/assets/icons/claudecode.svg';
import iconClineDark from '@/assets/icons/cline-dark.svg';
import iconCloudflare from '@/assets/icons/cloudflare.svg';
import iconCodebuddy from '@/assets/icons/codebuddy.svg';
import iconCodex from '@/assets/icons/codex.svg';
import iconCohere from '@/assets/icons/cohere.svg';
import iconContinueDark from '@/assets/icons/continue-dark.svg';
import iconCopilotDark from '@/assets/icons/copilot-dark.svg';
import iconCozeDark from '@/assets/icons/coze-dark.svg';
import iconCursorDark from '@/assets/icons/cursor-dark.svg';
import iconDeepinfra from '@/assets/icons/deepinfra.svg';
import iconDeepseek from '@/assets/icons/deepseek.svg';
import iconDevinDark from '@/assets/icons/devin-dark.svg';
import iconDify from '@/assets/icons/dify.svg';
import iconDoubao from '@/assets/icons/doubao.svg';
import iconFastgpt from '@/assets/icons/fastgpt.svg';
import iconFireworks from '@/assets/icons/fireworks.svg';
import iconGemini from '@/assets/icons/gemini.svg';
import iconGeminicli from '@/assets/icons/geminicli.svg';
import iconGithubDark from '@/assets/icons/github-dark.svg';
import iconGlm from '@/assets/icons/glm.svg';
import iconGo from '@/assets/icons/go.svg';
import iconGooseDark from '@/assets/icons/goose-dark.svg';
import iconGrokDark from '@/assets/icons/grok-dark.svg';
import iconGroqDark from '@/assets/icons/groq-dark.svg';
import iconHuggingface from '@/assets/icons/huggingface.svg';
import iconHunyuan from '@/assets/icons/hunyuan.svg';
import iconIflow from '@/assets/icons/iflow.svg';
import iconInternlm from '@/assets/icons/internlm.svg';
import iconJunie from '@/assets/icons/junie.svg';
import iconKilocodeDark from '@/assets/icons/kilocode-dark.svg';
import iconKimiDark from '@/assets/icons/kimi-dark.svg';
import iconKiroDark from '@/assets/icons/kiro-dark.svg';
import iconLmstudioDark from '@/assets/icons/lmstudio-dark.svg';
import iconLobehub from '@/assets/icons/lobehub.svg';
import iconLovable from '@/assets/icons/lovable.svg';
import iconManusDark from '@/assets/icons/manus-dark.svg';
import iconMeta from '@/assets/icons/meta.svg';
import iconMinimax from '@/assets/icons/minimax.svg';
import iconMistral from '@/assets/icons/mistral.svg';
import iconModelscope from '@/assets/icons/modelscope.svg';
import iconN8n from '@/assets/icons/n8n.svg';
import iconNodejs from '@/assets/icons/nodejs.svg';
import iconNovita from '@/assets/icons/novita.svg';
import iconNvidia from '@/assets/icons/nvidia.svg';
import iconOllamaDark from '@/assets/icons/ollama-dark.svg';
import iconOmp from '@/assets/icons/omp.svg';
import iconOpenaiDark from '@/assets/icons/openai-dark.svg';
import iconOpenclaw from '@/assets/icons/openclaw.svg';
import iconOpencodeDark from '@/assets/icons/opencode-dark.svg';
import iconOpenhands from '@/assets/icons/openhands.svg';
import iconOpenrouterDark from '@/assets/icons/openrouter-dark.svg';
import iconOpenwebuiDark from '@/assets/icons/openwebui-dark.svg';
import iconPerplexity from '@/assets/icons/perplexity.svg';
import iconPiDark from '@/assets/icons/pi-dark.svg';
import iconPoe from '@/assets/icons/poe.svg';
import iconPython from '@/assets/icons/python.svg';
import iconQoderDark from '@/assets/icons/qoder-dark.svg';
import iconQwen from '@/assets/icons/qwen.svg';
import iconReplit from '@/assets/icons/replit.svg';
import iconRooDark from '@/assets/icons/roo-dark.svg';
import iconSambanova from '@/assets/icons/sambanova.svg';
import iconSensenova from '@/assets/icons/sensenova.svg';
import iconSiliconflow from '@/assets/icons/siliconflow.svg';
import iconSpark from '@/assets/icons/spark.svg';
import iconStepfun from '@/assets/icons/stepfun.svg';
import iconTogether from '@/assets/icons/together.svg';
import iconTrae from '@/assets/icons/trae.svg';
import iconVercelDark from '@/assets/icons/vercel-dark.svg';
import iconVertex from '@/assets/icons/vertex.svg';
import iconVllm from '@/assets/icons/vllm.svg';
import iconVolcengine from '@/assets/icons/volcengine.svg';
import iconVscode from '@/assets/icons/vscode.svg';
import iconWindsurfDark from '@/assets/icons/windsurf-dark.svg';
import iconWorkbuddy from '@/assets/icons/workbuddy.svg';
import iconXiaomiDark from '@/assets/icons/xiaomi-dark.svg';
import iconYi from '@/assets/icons/yi.svg';
import iconZedDark from '@/assets/icons/zed-dark.svg';
import iconZenmuxDark from '@/assets/icons/zenmux-dark.svg';
import type { AfterEnterModel } from './storyModel';

export type BrandAccent = 'blue' | 'cyan' | 'emerald' | 'violet' | 'amber' | 'rose';

export interface ResolvedBrand {
  id: string;
  name: string;
  iconUrl: string | null;
  monogram: string;
  accent: BrandAccent;
  kind: 'model' | 'client';
}

export interface FloatingBrandMedallion extends ResolvedBrand {
  summaryText: string;
  compactStat: string;
}

export { cpampSymbolColor };

const hasWord = (text: string, word: string): boolean =>
  new RegExp(`(^|[^a-z0-9])${word}([^a-z0-9]|$)`).test(text);

function matchProviderGatewayBrand(lower: string, kind: 'model' | 'client'): ResolvedBrand | null {
  if (lower.includes('openrouter')) {
    return { id: 'openrouter', name: 'OpenRouter', iconUrl: iconOpenrouterDark, monogram: 'OR', accent: 'violet', kind };
  }
  if (lower.includes('azure') || lower.includes('foundry')) {
    return { id: 'azure', name: 'Azure', iconUrl: iconAzure, monogram: 'AZ', accent: 'blue', kind };
  }
  if (lower.includes('vertex')) {
    return { id: 'vertex', name: 'Vertex', iconUrl: iconVertex, monogram: 'VX', accent: 'blue', kind };
  }
  if (lower.includes('bedrock') || /(^|[^a-z])aws([^a-z]|$)/.test(lower) || lower.includes('amazon')) {
    return { id: 'bedrock', name: 'Bedrock', iconUrl: iconBedrock, monogram: 'BR', accent: 'amber', kind };
  }
  if (lower.includes('antigravity')) {
    return { id: 'antigravity', name: 'Antigravity', iconUrl: iconAntigravity, monogram: 'AG', accent: 'violet', kind };
  }
  if (lower.includes('aistudio') || lower.includes('ai-studio') || lower.includes('ai studio')) {
    return { id: 'aistudio', name: 'AI Studio', iconUrl: iconAistudioDark, monogram: 'AS', accent: 'blue', kind };
  }
  if (lower.includes('cloudflare') || lower.includes('workers-ai')) {
    return { id: 'cloudflare', name: 'Cloudflare', iconUrl: iconCloudflare, monogram: 'CF', accent: 'amber', kind };
  }
  if (lower.includes('siliconflow') || lower.includes('siliconcloud')) {
    return { id: 'siliconflow', name: 'SiliconFlow', iconUrl: iconSiliconflow, monogram: 'SF', accent: 'violet', kind };
  }
  if (lower.includes('together')) {
    return { id: 'together', name: 'Together', iconUrl: iconTogether, monogram: 'TG', accent: 'blue', kind };
  }
  if (lower.includes('fireworks')) {
    return { id: 'fireworks', name: 'Fireworks', iconUrl: iconFireworks, monogram: 'FW', accent: 'violet', kind };
  }
  if (lower.includes('groq')) {
    return { id: 'groq', name: 'Groq', iconUrl: iconGroqDark, monogram: 'GQ', accent: 'amber', kind };
  }
  if (lower.includes('cerebras')) {
    return { id: 'cerebras', name: 'Cerebras', iconUrl: iconCerebras, monogram: 'CB', accent: 'violet', kind };
  }
  if (lower.includes('sambanova')) {
    return { id: 'sambanova', name: 'SambaNova', iconUrl: iconSambanova, monogram: 'SN', accent: 'amber', kind };
  }
  if (lower.includes('deepinfra')) {
    return { id: 'deepinfra', name: 'DeepInfra', iconUrl: iconDeepinfra, monogram: 'DI', accent: 'blue', kind };
  }
  if (lower.includes('novita')) {
    return { id: 'novita', name: 'Novita', iconUrl: iconNovita, monogram: 'NV', accent: 'violet', kind };
  }
  if (lower.includes('zenmux')) {
    return { id: 'zenmux', name: 'ZenMux', iconUrl: iconZenmuxDark, monogram: 'ZM', accent: 'cyan', kind };
  }
  if (lower.includes('vercel')) {
    return { id: 'vercel', name: 'Vercel', iconUrl: iconVercelDark, monogram: 'VC', accent: 'cyan', kind };
  }
  if (lower.includes('poe')) {
    return { id: 'poe', name: 'Poe', iconUrl: iconPoe, monogram: 'PE', accent: 'violet', kind };
  }
  if (lower.includes('ollama')) {
    return { id: 'ollama', name: 'Ollama', iconUrl: iconOllamaDark, monogram: 'OL', accent: 'cyan', kind };
  }
  if (lower.includes('lmstudio') || lower.includes('lm-studio')) {
    return { id: 'lmstudio', name: 'LM Studio', iconUrl: iconLmstudioDark, monogram: 'LM', accent: 'violet', kind };
  }
  if (lower.includes('vllm')) {
    return { id: 'vllm', name: 'vLLM', iconUrl: iconVllm, monogram: 'VL', accent: 'amber', kind };
  }
  if (lower.includes('huggingface') || /(^|[^a-z])hf([-_/.]|$)/.test(lower)) {
    return { id: 'huggingface', name: 'Hugging Face', iconUrl: iconHuggingface, monogram: 'HF', accent: 'amber', kind };
  }
  if (lower.includes('modelscope')) {
    return { id: 'modelscope', name: 'ModelScope', iconUrl: iconModelscope, monogram: 'MS', accent: 'violet', kind };
  }
  if (lower.includes('github')) {
    return { id: 'github', name: 'GitHub', iconUrl: iconGithubDark, monogram: 'GH', accent: 'cyan', kind };
  }
  if (lower.includes('volcengine') || lower.includes('volc') || lower.includes('bytedance') || /(^|[^a-z])ark([^a-z]|$)/.test(lower)) {
    return { id: 'volcengine', name: 'Volcengine', iconUrl: iconVolcengine, monogram: 'VE', accent: 'blue', kind };
  }
  if (lower.includes('iflow')) {
    return { id: 'iflow', name: 'iFlow', iconUrl: iconIflow, monogram: 'IF', accent: 'blue', kind };
  }
  return null;
}

export function resolveModelBrand(modelName: string): ResolvedBrand {
  const lower = modelName.trim().toLowerCase();
  if (lower.includes('claude')) {
    return { id: 'claude', name: 'Claude', iconUrl: iconClaude, monogram: 'CL', accent: 'amber', kind: 'model' };
  }
  if (lower.includes('codex')) {
    return { id: 'codex', name: 'Codex', iconUrl: iconCodex, monogram: 'CX', accent: 'violet', kind: 'model' };
  }
  if (lower.includes('gemini') || lower.includes('gemma') || lower.includes('imagen') || lower.includes('veo')) {
    return { id: 'gemini', name: 'Gemini', iconUrl: iconGemini, monogram: 'GM', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('deepseek')) {
    return { id: 'deepseek', name: 'DeepSeek', iconUrl: iconDeepseek, monogram: 'DS', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('kimi') || lower.includes('moonshot')) {
    return { id: 'kimi', name: 'Kimi', iconUrl: iconKimiDark, monogram: 'KM', accent: 'cyan', kind: 'model' };
  }
  if (lower.includes('glm') || lower.includes('chatglm') || lower.includes('zhipu') || lower.includes('z.ai') || lower.includes('cogview')) {
    return { id: 'glm', name: 'GLM', iconUrl: iconGlm, monogram: 'GL', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('qwen') || lower.includes('qwq') || lower.includes('qvq') || lower.includes('dashscope') || lower.includes('tongyi') || lower.includes('wanx')) {
    return { id: 'qwen', name: 'Qwen', iconUrl: iconQwen, monogram: 'QW', accent: 'violet', kind: 'model' };
  }
  if (lower.includes('minimax') || lower.includes('abab')) {
    return { id: 'minimax', name: 'MiniMax', iconUrl: iconMinimax, monogram: 'MM', accent: 'rose', kind: 'model' };
  }
  if (lower.includes('grok') || lower.includes('xai') || lower.includes('x.ai')) {
    return { id: 'grok', name: 'Grok', iconUrl: iconGrokDark, monogram: 'GK', accent: 'cyan', kind: 'model' };
  }
  if (
    lower.includes('mistral') ||
    lower.includes('mixtral') ||
    lower.includes('codestral') ||
    lower.includes('pixtral') ||
    lower.includes('ministral') ||
    lower.includes('devstral') ||
    lower.includes('magistral')
  ) {
    return { id: 'mistral', name: 'Mistral', iconUrl: iconMistral, monogram: 'MI', accent: 'amber', kind: 'model' };
  }
  if (lower.includes('cohere') || lower.includes('command-r') || lower.includes('command-a') || /(^|[^a-z])aya([-_.]|$)/.test(lower)) {
    return { id: 'cohere', name: 'Cohere', iconUrl: iconCohere, monogram: 'CO', accent: 'emerald', kind: 'model' };
  }
  if (lower.includes('perplexity') || lower.includes('sonar')) {
    return { id: 'perplexity', name: 'Perplexity', iconUrl: iconPerplexity, monogram: 'PX', accent: 'cyan', kind: 'model' };
  }
  if (lower.includes('doubao') || lower.includes('seed-')) {
    return { id: 'doubao', name: 'Doubao', iconUrl: iconDoubao, monogram: 'DB', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('hunyuan') || lower.includes('tencent')) {
    return { id: 'hunyuan', name: 'Hunyuan', iconUrl: iconHunyuan, monogram: 'HY', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('ernie') || lower.includes('wenxin') || lower.includes('baidu') || lower.includes('qianfan')) {
    return { id: 'baidu', name: 'ERNIE', iconUrl: iconBaidu, monogram: 'BD', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('stepfun') || /(^|[^a-z])step[-_0-9]/.test(lower)) {
    return { id: 'stepfun', name: 'StepFun', iconUrl: iconStepfun, monogram: 'ST', accent: 'cyan', kind: 'model' };
  }
  if (lower.includes('baichuan')) {
    return { id: 'baichuan', name: 'Baichuan', iconUrl: iconBaichuan, monogram: 'BC', accent: 'amber', kind: 'model' };
  }
  if (lower.includes('01ai') || lower.includes('01.ai') || /(^|[^a-z])yi[-_.]/.test(lower)) {
    return { id: 'yi', name: 'Yi', iconUrl: iconYi, monogram: 'YI', accent: 'emerald', kind: 'model' };
  }
  if (lower.includes('spark') || lower.includes('iflytek') || lower.includes('xinghuo')) {
    return { id: 'spark', name: 'Spark', iconUrl: iconSpark, monogram: 'SP', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('sensenova') || lower.includes('sensetime')) {
    return { id: 'sensenova', name: 'SenseNova', iconUrl: iconSensenova, monogram: 'SN', accent: 'violet', kind: 'model' };
  }
  if (lower.includes('internlm') || lower.includes('internvl')) {
    return { id: 'internlm', name: 'InternLM', iconUrl: iconInternlm, monogram: 'IL', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('mimo') || lower.includes('xiaomi')) {
    return { id: 'xiaomi', name: 'MiMo', iconUrl: iconXiaomiDark, monogram: 'MI', accent: 'amber', kind: 'model' };
  }
  if (lower.includes('nvidia') || lower.includes('nemotron')) {
    return { id: 'nvidia', name: 'NVIDIA', iconUrl: iconNvidia, monogram: 'NV', accent: 'emerald', kind: 'model' };
  }
  if (lower.includes('llama') || lower.includes('meta')) {
    return { id: 'meta', name: 'Llama', iconUrl: iconMeta, monogram: 'MT', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('devin')) {
    return { id: 'devin', name: 'Devin', iconUrl: iconDevinDark, monogram: 'DV', accent: 'cyan', kind: 'model' };
  }
  if (
    lower.includes('gpt') ||
    lower.includes('openai') ||
    lower.includes('chatgpt') ||
    lower.includes('dall-e') ||
    lower.includes('whisper') ||
    lower.includes('text-embedding') ||
    /(^|[^a-z])o[134]([-_.]|$)/.test(lower)
  ) {
    return { id: 'openai', name: 'OpenAI', iconUrl: iconOpenaiDark, monogram: 'OA', accent: 'emerald', kind: 'model' };
  }
  if (lower.includes('google')) {
    return { id: 'gemini', name: 'Gemini', iconUrl: iconGemini, monogram: 'GM', accent: 'blue', kind: 'model' };
  }
  if (lower.includes('anthropic')) {
    return { id: 'anthropic', name: 'Anthropic', iconUrl: iconAnthropicDark, monogram: 'AN', accent: 'amber', kind: 'model' };
  }

  const gateway = matchProviderGatewayBrand(lower, 'model');
  if (gateway) return gateway;

  const clean = modelName.replace(/[^a-zA-Z0-9]/g, '').slice(0, 2).toUpperCase() || 'AI';
  return { id: `model-${clean.toLowerCase()}`, name: modelName, iconUrl: null, monogram: clean, accent: 'cyan', kind: 'model' };
}

export function resolveClientBrand(category: string, label: string): ResolvedBrand {
  const lower = `${category} ${label}`.toLowerCase();
  const displayName = label || category;
  if (
    lower === 'omp' ||
    lower.startsWith('omp/') ||
    lower.startsWith('omp-') ||
    lower.includes('oh-my-pi') ||
    hasWord(lower, 'omp')
  ) {
    return { id: 'client-omp', name: displayName, iconUrl: iconOmp, monogram: 'OMP', accent: 'violet', kind: 'client' };
  }
  if (lower.includes('workbuddy')) {
    return { id: 'client-workbuddy', name: displayName, iconUrl: iconWorkbuddy, monogram: 'WB', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('codebuddy')) {
    return { id: 'client-codebuddy', name: displayName, iconUrl: iconCodebuddy, monogram: 'CB', accent: 'cyan', kind: 'client' };
  }
  if (lower.includes('claude-code') || lower.includes('claude code') || lower.includes('claude-cli')) {
    return { id: 'client-claude-code', name: 'Claude Code', iconUrl: iconClaudecode, monogram: 'CC', accent: 'amber', kind: 'client' };
  }
  if (lower.includes('codex')) {
    return { id: 'client-codex', name: 'Codex CLI', iconUrl: iconCodex, monogram: 'CX', accent: 'violet', kind: 'client' };
  }
  if (lower.includes('gemini-cli') || lower.includes('gemini cli')) {
    return { id: 'client-gemini-cli', name: 'Gemini CLI', iconUrl: iconGeminicli, monogram: 'GC', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('cursor')) {
    return { id: 'client-cursor', name: displayName, iconUrl: iconCursorDark, monogram: 'CR', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('windsurf') || lower.includes('codeium')) {
    return { id: 'client-windsurf', name: displayName, iconUrl: iconWindsurfDark, monogram: 'WS', accent: 'emerald', kind: 'client' };
  }
  if (lower.includes('roocode') || lower.includes('roo-code') || hasWord(lower, 'roo')) {
    return { id: 'client-roo', name: displayName, iconUrl: iconRooDark, monogram: 'RO', accent: 'violet', kind: 'client' };
  }
  if (lower.includes('cline')) {
    return { id: 'client-cline', name: displayName, iconUrl: iconClineDark, monogram: 'CL', accent: 'cyan', kind: 'client' };
  }
  if (lower.includes('opencode')) {
    return { id: 'client-opencode', name: displayName, iconUrl: iconOpencodeDark, monogram: 'OC', accent: 'emerald', kind: 'client' };
  }
  if (lower.includes('cherry-studio') || lower.includes('cherrystudio') || hasWord(lower, 'cherry')) {
    return { id: 'client-cherry', name: displayName, iconUrl: iconCherryStudio, monogram: 'CS', accent: 'rose', kind: 'client' };
  }
  if (lower.includes('trae')) {
    return { id: 'client-trae', name: displayName, iconUrl: iconTrae, monogram: 'TR', accent: 'emerald', kind: 'client' };
  }
  if (lower.includes('kiro')) {
    return { id: 'client-kiro', name: displayName, iconUrl: iconKiroDark, monogram: 'KR', accent: 'violet', kind: 'client' };
  }
  if (lower.includes('openwebui') || lower.includes('open-webui')) {
    return { id: 'client-openwebui', name: displayName, iconUrl: iconOpenwebuiDark, monogram: 'OW', accent: 'cyan', kind: 'client' };
  }
  if (lower.includes('copilot')) {
    return { id: 'client-copilot', name: displayName, iconUrl: iconCopilotDark, monogram: 'CP', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('devin')) {
    return { id: 'client-devin', name: displayName, iconUrl: iconDevinDark, monogram: 'DV', accent: 'cyan', kind: 'client' };
  }
  if (lower.includes('vscode') || lower.includes('visual studio code')) {
    return { id: 'client-vscode', name: displayName, iconUrl: iconVscode, monogram: 'VS', accent: 'blue', kind: 'client' };
  }
  if (hasWord(lower, 'aider')) {
    return { id: 'client-aider', name: displayName, iconUrl: iconAiderDark, monogram: 'AD', accent: 'emerald', kind: 'client' };
  }
  if (hasWord(lower, 'continue')) {
    return { id: 'client-continue', name: displayName, iconUrl: iconContinueDark, monogram: 'CT', accent: 'blue', kind: 'client' };
  }
  if (hasWord(lower, 'zed')) {
    return { id: 'client-zed', name: displayName, iconUrl: iconZedDark, monogram: 'ZD', accent: 'blue', kind: 'client' };
  }
  if (hasWord(lower, 'amp') || lower.includes('sourcegraph-amp')) {
    return { id: 'client-amp', name: displayName, iconUrl: iconAmp, monogram: 'AM', accent: 'rose', kind: 'client' };
  }
  if (hasWord(lower, 'goose')) {
    return { id: 'client-goose', name: displayName, iconUrl: iconGooseDark, monogram: 'GS', accent: 'cyan', kind: 'client' };
  }
  if (lower.includes('kilo-code') || lower.includes('kilocode')) {
    return { id: 'client-kilocode', name: displayName, iconUrl: iconKilocodeDark, monogram: 'KC', accent: 'amber', kind: 'client' };
  }
  if (lower.includes('openhands')) {
    return { id: 'client-openhands', name: displayName, iconUrl: iconOpenhands, monogram: 'OH', accent: 'amber', kind: 'client' };
  }
  if (lower.includes('qoder')) {
    return { id: 'client-qoder', name: displayName, iconUrl: iconQoderDark, monogram: 'QD', accent: 'emerald', kind: 'client' };
  }
  if (lower.includes('lobe-chat') || lower.includes('lobechat') || lower.includes('lobehub')) {
    return { id: 'client-lobehub', name: displayName, iconUrl: iconLobehub, monogram: 'LH', accent: 'blue', kind: 'client' };
  }
  if (hasWord(lower, 'dify')) {
    return { id: 'client-dify', name: displayName, iconUrl: iconDify, monogram: 'DF', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('fastgpt')) {
    return { id: 'client-fastgpt', name: displayName, iconUrl: iconFastgpt, monogram: 'FG', accent: 'blue', kind: 'client' };
  }
  if (hasWord(lower, 'n8n')) {
    return { id: 'client-n8n', name: displayName, iconUrl: iconN8n, monogram: 'N8', accent: 'rose', kind: 'client' };
  }
  if (hasWord(lower, 'coze')) {
    return { id: 'client-coze', name: displayName, iconUrl: iconCozeDark, monogram: 'CZ', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('openclaw')) {
    return { id: 'client-openclaw', name: displayName, iconUrl: iconOpenclaw, monogram: 'OC', accent: 'rose', kind: 'client' };
  }
  if (hasWord(lower, 'manus')) {
    return { id: 'client-manus', name: displayName, iconUrl: iconManusDark, monogram: 'MN', accent: 'cyan', kind: 'client' };
  }
  if (lower.includes('replit')) {
    return { id: 'client-replit', name: displayName, iconUrl: iconReplit, monogram: 'RP', accent: 'amber', kind: 'client' };
  }
  if (lower.includes('lovable')) {
    return { id: 'client-lovable', name: displayName, iconUrl: iconLovable, monogram: 'LV', accent: 'rose', kind: 'client' };
  }
  if (hasWord(lower, 'junie')) {
    return { id: 'client-junie', name: displayName, iconUrl: iconJunie, monogram: 'JN', accent: 'emerald', kind: 'client' };
  }
  if (lower.includes('deepseek-harness')) {
    return { id: 'client-deepseek', name: displayName, iconUrl: iconDeepseek, monogram: 'DS', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('antigravity')) {
    return { id: 'client-antigravity', name: displayName, iconUrl: iconAntigravity, monogram: 'AG', accent: 'violet', kind: 'client' };
  }
  if (lower.includes('kimi-cli') || lower.includes('kimi-code')) {
    return { id: 'client-kimi', name: displayName, iconUrl: iconKimiDark, monogram: 'KM', accent: 'cyan', kind: 'client' };
  }
  if (lower.includes('qwen-code')) {
    return { id: 'client-qwen', name: displayName, iconUrl: iconQwen, monogram: 'QW', accent: 'violet', kind: 'client' };
  }
  if (lower.includes('minimax-code')) {
    return { id: 'client-minimax', name: displayName, iconUrl: iconMinimax, monogram: 'MM', accent: 'rose', kind: 'client' };
  }
  if (lower.includes('grok-build')) {
    return { id: 'client-grok', name: displayName, iconUrl: iconGrokDark, monogram: 'GK', accent: 'cyan', kind: 'client' };
  }
  if (hasWord(lower, 'v0') || lower.includes('vercel-ai-sdk')) {
    return { id: 'client-vercel', name: displayName, iconUrl: iconVercelDark, monogram: 'V0', accent: 'cyan', kind: 'client' };
  }
  if (lower.includes('openai-sdk')) {
    return { id: 'client-openai-sdk', name: displayName, iconUrl: iconOpenaiDark, monogram: 'OA', accent: 'emerald', kind: 'client' };
  }
  if (lower.includes('anthropic-sdk')) {
    return { id: 'client-anthropic-sdk', name: displayName, iconUrl: iconAnthropicDark, monogram: 'AN', accent: 'amber', kind: 'client' };
  }
  if (lower.includes('sdk-python') || lower.includes('python-httpx') || lower.includes('python-requests')) {
    return { id: 'client-python', name: displayName, iconUrl: iconPython, monogram: 'PY', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('sdk-js') || lower.includes('node-http')) {
    return { id: 'client-nodejs', name: displayName, iconUrl: iconNodejs, monogram: 'JS', accent: 'emerald', kind: 'client' };
  }
  if (lower.includes('sdk-go') || lower.includes('go-http-client') || lower.includes('go-resty')) {
    return { id: 'client-go', name: displayName, iconUrl: iconGo, monogram: 'GO', accent: 'cyan', kind: 'client' };
  }
  if (hasWord(lower, 'pi') || lower.includes('pi-cli') || lower.includes('pi-agent')) {
    return { id: 'client-pi', name: displayName, iconUrl: iconPiDark, monogram: 'PI', accent: 'violet', kind: 'client' };
  }
  if (lower.includes('claude')) {
    return { id: 'client-claude', name: displayName, iconUrl: iconClaude, monogram: 'CL', accent: 'amber', kind: 'client' };
  }
  if (lower.includes('gemini')) {
    return { id: 'client-gemini', name: displayName, iconUrl: iconGemini, monogram: 'GM', accent: 'blue', kind: 'client' };
  }
  if (lower.includes('openai') || lower.includes('chatgpt')) {
    return { id: 'client-openai', name: displayName, iconUrl: iconOpenaiDark, monogram: 'OA', accent: 'emerald', kind: 'client' };
  }

  const gateway = matchProviderGatewayBrand(lower, 'client');
  if (gateway) return { ...gateway, id: `client-${gateway.id}`, name: displayName };

  const letters = displayName.replace(/[^a-zA-Z0-9]/g, '').slice(0, 3).toUpperCase() || 'CLI';
  return { id: `client-${letters.toLowerCase()}`, name: displayName, iconUrl: null, monogram: letters, accent: 'cyan', kind: 'client' };
}

/**
 * Collects up to `maxCount` distinct real model & client brand medallions
 * observed in this user's annual snapshot for floating spatial depth.
 */
export function collectFloatingBrandMedallions(
  model: AfterEnterModel,
  formatTokens: (tokens: number) => string,
  callsUnit: string,
  clientRoleLabel: string,
  maxCount = 6
): FloatingBrandMedallion[] {
  const result: FloatingBrandMedallion[] = [];
  const seenIconKeys = new Set<string>();

  // 1. Aggregate model families by real token volume
  const familyTotals = new Map<
    string,
    { brand: ResolvedBrand; count: number; tokens: number; calls: number }
  >();
  for (const m of model.models) {
    const brand = resolveModelBrand(m.name);
    const prev = familyTotals.get(brand.id);
    if (prev) {
      prev.count += 1;
      prev.tokens += m.tokens;
      prev.calls += m.calls;
    } else {
      familyTotals.set(brand.id, { brand, count: 1, tokens: m.tokens, calls: m.calls });
    }
  }
  const sortedFamilies = Array.from(familyTotals.values()).sort((a, b) => b.tokens - a.tokens);

  // 2. Prioritize distinct top clients (up to 2) + distinct SVG model brands (up to 4)
  const clientCandidates = model.topClients.slice(0, 3);
  const fallbackClientLabel = model.peakDayClues?.topClientLabel?.trim() || '';
  const isGenericClient = /^(other|unknown|unclassified|其他|未知)$/i.test(fallbackClientLabel);
  if (clientCandidates.length === 0 && fallbackClientLabel && !isGenericClient) {
    const brand = resolveClientBrand(fallbackClientLabel, fallbackClientLabel);
    seenIconKeys.add(brand.id);
    result.push({
      ...brand,
      summaryText: `${brand.name} · ${clientRoleLabel}`,
      compactStat: clientRoleLabel,
    });
  } else {
    for (const c of clientCandidates) {
      if (result.length >= 2) break;
      const brand = resolveClientBrand(c.category, c.label);
      if (seenIconKeys.has(brand.id)) continue;
      seenIconKeys.add(brand.id);
      result.push({
        ...brand,
        summaryText: `${brand.name} · ${clientRoleLabel} · ${c.calls.toLocaleString()} ${callsUnit} (${c.sharePct.toFixed(1)}%)`,
        compactStat: `${c.sharePct.toFixed(1)}% · ${c.calls.toLocaleString()} ${callsUnit}`,
      });
    }
  }

  for (const fam of sortedFamilies) {
    if (result.length >= maxCount) break;
    if (!fam.brand.iconUrl && result.length >= 4) continue;
    if (seenIconKeys.has(fam.brand.id)) continue;
    seenIconKeys.add(fam.brand.id);
    result.push({
      ...fam.brand,
      summaryText: `${fam.brand.name} · ${formatTokens(fam.tokens)} · ${fam.calls.toLocaleString()} ${callsUnit}`,
      compactStat: `${formatTokens(fam.tokens)} · ${fam.calls.toLocaleString()} ${callsUnit}`,
    });
  }

  // Fill remaining slots with any other real clients if fewer than maxCount
  for (const c of model.topClients) {
    if (result.length >= maxCount) break;
    const brand = resolveClientBrand(c.category, c.label);
    if (seenIconKeys.has(brand.id)) continue;
    seenIconKeys.add(brand.id);
    result.push({
      ...brand,
      summaryText: `${brand.name} · ${clientRoleLabel} · ${c.calls.toLocaleString()} ${callsUnit} (${c.sharePct.toFixed(1)}%)`,
      compactStat: `${c.sharePct.toFixed(1)}% · ${c.calls.toLocaleString()} ${callsUnit}`,
    });
  }

  return result;
}
