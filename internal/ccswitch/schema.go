package ccswitch

const (
	AppClaude = "claude"
	AppCodex  = "codex"
	AppGemini = "gemini"

	AuthModeAPIKey        = "api_key"
	AuthModeOfficialLogin = "official_login"

	DefaultAnthropicBaseURL = "https://api.anthropic.com"
	DefaultOpenAIBaseURL    = "https://api.openai.com/v1"
)

// schemaDDL matches the official CC Switch SQLite schema (~/.cc-switch/cc-switch.db)
// 1:1 so bundled data/cc-switch/cc-switch.db and host ~/.cc-switch/cc-switch.db are
// directly interoperable.
const schemaDDL = `
CREATE TABLE IF NOT EXISTS providers (
	id TEXT NOT NULL,
	app_type TEXT NOT NULL,
	name TEXT NOT NULL,
	settings_config TEXT NOT NULL,
	website_url TEXT,
	category TEXT,
	created_at INTEGER,
	sort_index INTEGER,
	notes TEXT,
	icon TEXT,
	icon_color TEXT,
	meta TEXT NOT NULL DEFAULT '{}',
	is_current BOOLEAN NOT NULL DEFAULT 0,
	in_failover_queue BOOLEAN NOT NULL DEFAULT 0,
	cost_multiplier TEXT NOT NULL DEFAULT '1.0',
	limit_daily_usd TEXT,
	limit_monthly_usd TEXT,
	provider_type TEXT,
	PRIMARY KEY (id, app_type)
);

CREATE INDEX IF NOT EXISTS idx_providers_failover
	ON providers(app_type, in_failover_queue, sort_index);

CREATE TABLE IF NOT EXISTS provider_endpoints (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	provider_id TEXT NOT NULL,
	app_type TEXT NOT NULL,
	url TEXT NOT NULL,
	added_at INTEGER,
	FOREIGN KEY (provider_id, app_type) REFERENCES providers(id, app_type) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT
);

CREATE TABLE IF NOT EXISTS proxy_live_backup (
	app_type TEXT PRIMARY KEY,
	original_config TEXT NOT NULL,
	backed_up_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS provider_health (
	provider_id TEXT NOT NULL,
	app_type TEXT NOT NULL,
	is_healthy INTEGER NOT NULL DEFAULT 1,
	consecutive_failures INTEGER NOT NULL DEFAULT 0,
	last_success_at TEXT,
	last_failure_at TEXT,
	last_error TEXT,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (provider_id, app_type),
	FOREIGN KEY (provider_id, app_type) REFERENCES providers(id, app_type) ON DELETE CASCADE
);
`

type starterTemplate struct {
	id             string
	appType        string
	name           string
	category       string
	websiteURL     string
	notes          string
	settingsConfig string
	sortIndex      int
}

var defaultStarterTemplates = []starterTemplate{
	{
		id:             "anthropic-official",
		appType:        AppClaude,
		name:           "Anthropic Claude (API)",
		category:       "custom",
		websiteURL:     "https://console.anthropic.com",
		notes:          "Anthropic 官方或兼容 Messages 网关（需填写密钥）",
		settingsConfig: `{"env":{"ANTHROPIC_BASE_URL":"https://api.anthropic.com","ANTHROPIC_AUTH_TOKEN":"","ANTHROPIC_MODEL":"claude-sonnet-4-5"}}`,
		sortIndex:      10,
	},
	{
		id:             "claude-subscription",
		appType:        AppClaude,
		name:           "Claude Code 官方订阅登录",
		category:       "official",
		websiteURL:     "https://claude.ai",
		notes:          "复用宿主机 ~/.claude/.credentials.json 官方 OAuth 登录态",
		settingsConfig: `{"env":{}}`,
		sortIndex:      15,
	},
	{
		id:             "glm-coding-claude",
		appType:        AppClaude,
		name:           "智谱 GLM-4.7 (Anthropic 兼容)",
		category:       "relay",
		websiteURL:     "https://open.bigmodel.cn",
		notes:          "智谱 Anthropic 兼容端点",
		settingsConfig: `{"env":{"ANTHROPIC_BASE_URL":"https://open.bigmodel.cn/api/anthropic","ANTHROPIC_AUTH_TOKEN":"","ANTHROPIC_MODEL":"glm-4.7"}}`,
		sortIndex:      20,
	},
	{
		id:             "minimax-claude",
		appType:        AppClaude,
		name:           "MiniMax M2 (Anthropic 兼容)",
		category:       "relay",
		websiteURL:     "https://platform.minimaxi.com",
		notes:          "MiniMax Anthropic 兼容端点",
		settingsConfig: `{"env":{"ANTHROPIC_BASE_URL":"https://api.minimaxi.com/anthropic","ANTHROPIC_AUTH_TOKEN":"","ANTHROPIC_MODEL":"MiniMax-M2"}}`,
		sortIndex:      30,
	},
	{
		id:             "kimi-claude",
		appType:        AppClaude,
		name:           "Kimi Moonshot (Anthropic 兼容)",
		category:       "relay",
		websiteURL:     "https://platform.moonshot.cn",
		notes:          "Moonshot Anthropic 兼容端点",
		settingsConfig: `{"env":{"ANTHROPIC_BASE_URL":"https://api.moonshot.cn/anthropic","ANTHROPIC_AUTH_TOKEN":"","ANTHROPIC_MODEL":"kimi-k2-0905-preview"}}`,
		sortIndex:      40,
	},
	{
		id:             "openai-official",
		appType:        AppCodex,
		name:           "OpenAI GPT-5 / Codex (API)",
		category:       "custom",
		websiteURL:     "https://platform.openai.com",
		notes:          "OpenAI 官方或兼容 Responses/Chat 网关（需填写密钥）",
		settingsConfig: `{"auth":{"OPENAI_API_KEY":""},"config":"model_provider = \"openai\"\nmodel = \"gpt-5.2\"\n\n[model_providers.openai]\nname = \"OpenAI\"\nbase_url = \"https://api.openai.com/v1\"\nwire_api = \"responses\"\n"}`,
		sortIndex:      10,
	},
	{
		id:             "codex-subscription",
		appType:        AppCodex,
		name:           "ChatGPT Codex 官方登录",
		category:       "official",
		websiteURL:     "https://chatgpt.com",
		notes:          "复用宿主机 ~/.codex/auth.json 官方登录态",
		settingsConfig: `{"auth":{},"config":"model = \"gpt-5.2-codex\"\n"}`,
		sortIndex:      15,
	},
	{
		id:             "deepseek-codex",
		appType:        AppCodex,
		name:           "DeepSeek V3.2 (OpenAI 兼容)",
		category:       "relay",
		websiteURL:     "https://platform.deepseek.com",
		notes:          "DeepSeek OpenAI Chat Completions 兼容端点",
		settingsConfig: `{"auth":{"OPENAI_API_KEY":""},"config":"model_provider = \"deepseek\"\nmodel = \"deepseek-chat\"\n\n[model_providers.deepseek]\nname = \"DeepSeek\"\nbase_url = \"https://api.deepseek.com/v1\"\nwire_api = \"chat\"\n"}`,
		sortIndex:      20,
	},
	{
		id:             "modelscope-codex",
		appType:        AppCodex,
		name:           "ModelScope 魔搭 (OpenAI 兼容)",
		category:       "relay",
		websiteURL:     "https://modelscope.cn",
		notes:          "ModelScope API-Inference 兼容端点",
		settingsConfig: `{"auth":{"OPENAI_API_KEY":""},"config":"model_provider = \"modelscope\"\nmodel = \"Qwen/Qwen3-Coder-480B-A35B-Instruct\"\n\n[model_providers.modelscope]\nname = \"ModelScope\"\nbase_url = \"https://api-inference.modelscope.cn/v1\"\nwire_api = \"chat\"\n"}`,
		sortIndex:      30,
	},
}
