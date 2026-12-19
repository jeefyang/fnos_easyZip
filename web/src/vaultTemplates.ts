export type VaultTemplateFormat = "json" | "csv" | "txt";

export interface VaultTemplateInfo {
  label: string;
  fileName: string;
  mime: string;
  description: string;
  examples: string[];
  content: string;
}

export const vaultTemplates: Record<VaultTemplateFormat, VaultTemplateInfo> = {
  json: {
    label: "JSON",
    fileName: "easyzip-vault-template.json",
    mime: "application/json",
    description: "支持一维密码数组、{ category, list } 分组对象，或带 name / password / category / tags / note 的条目数组。",
    examples: [
      '["密码一", "密码二"]',
      '{"category": "常用", "list": ["密码一", "密码二"]}'
    ],
    content: JSON.stringify({
      category: "常用",
      list: ["解压密码示例一", "解压密码示例二"]
    }, null, 2) + "\n"
  },
  csv: {
    label: "CSV",
    fileName: "easyzip-vault-template.csv",
    mime: "text/csv",
    description: "表头至少包含 password，可选 category、note、name、tags（多个标签用 | 或 ; 分隔）。",
    examples: ["password,category,note"],
    content: "password,category,note\n解压密码示例一,常用,家里 NAS 备份\n解压密码示例二,工作,\n"
  },
  txt: {
    label: "TXT",
    fileName: "easyzip-vault-template.txt",
    mime: "text/plain",
    description: "每行一个密码，空行与首尾空白自动跳过；导入成功后可统一选择分类。",
    examples: ["每行一个密码"],
    content: "解压密码示例一\n解压密码示例二\n"
  }
};
