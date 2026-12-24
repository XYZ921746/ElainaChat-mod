/*
 * 宿主内部全局声明：只给带 `// @ts-check` 的宿主文件做静态检查用，不是插件契约。
 * 插件可见的接口在 elaina-host.d.ts。
 */

/** 宿主全局 state（core-state.js 定义）：给全仓 `state.xxx` 提供补全与拼写检查。 */
interface ElainaState {
    voiceState: string;
    settings: Record<string, any>;
    characterCard: Record<string, any>;
    characterCards: any[];
    currentCardId: string;
    conversations: any[];
    currentConversationId: string | null;
    categories: any[];
    activeCategoryId: string | null;
    favorites: any[];
    notesMode: boolean;
    diaryMode: boolean;
    memoryPageMode: boolean;
    achievementsMode: boolean;
    conversationPromptMode: boolean;
    diaryFilterConvId: string;
    memoryFilterConvId: string;
    notesTab: string;
    selectedFavoriteId: string | null;
    catModalExpanded: Record<string, any>;
    thinkingMessageId: string | null;
    memoryCore: any;
    memorySummaryRunning: boolean;
    userProfile: { name: string; avatar: string; impression: string };
    userImpressionRunning: boolean;
    announcement: any;
    announcementLoading: boolean;
}

/** 宿主全局配置（core-config.js 定义）。 */
declare const DEFAULT_SETTINGS: Record<string, any>;
declare const DEFAULT_CHARACTER_CARD: Record<string, any>;

interface Window {
    /** 宿主内部桥（core.js 暴露给插件系统取用，插件不直接访问）。 */
    ElainaHost: Record<string, any>;
    /** 插件系统对外接口工厂（mods-api.js 装配，宿主内部使用，插件走 window.ElainaMods）。 */
    ElainaModsApi: (deps: any) => any;
    /** 记忆页外部页签接口（memory-page.js 定义）。 */
    ElainaMemoryViews?: { register(spec: any): any };
    /** 按宿主渲染完消息后补画 chat.message.actions 插槽（host-slots.js 导出）。 */
    decorateMessageSlots?: (root: ParentNode | Document) => void;
    /** 宿主插槽名清单与消息补画入口（host-slots.js 导出）。 */
    ElainaHostSlots?: { names(): string[]; decorateMessageSlots: (root: ParentNode | Document) => void };
}
