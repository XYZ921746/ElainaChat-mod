/*
 * 插件可见的宿主接口类型声明（给 mod 作者提供编辑器签名提示；不引入构建，纯声明）。
 * 形状来源：web/js/mods-host.js 的 coreHostApi 与各能力组工厂、web/js/mods-api.js 的对外接口。
 * 只声明插件确实能拿到的成员：core 组永远给，其余按 manifest.capabilities 声明的能力组条件展开。
 * 加/改 host API 时同步改这里：scripts/check-mod.mjs 会比对它与 HOST_API_GROUPS / HOST_CAPABILITIES。
 */

/** host.has(name) 的合法参数（与 mods-utils.js 的 HOST_CAPABILITIES 键集合一致）。 */
type HostCapability =
    | 'sendUserMessage'
    | 'refreshAutoConversationTitle'
    | 'renderText'
    | 'dialogs'
    | 'theme'
    | 'achievements'
    | 'desktopWindow'
    | 'appUi'
    | 'agentTools'
    | 'conversations'
    | 'speech'
    | 'dictation'
    | 'proactiveMessage'
    | 'localServer';

/** `host.require(key)` 的返回：找到且就绪时给出对方插件的句柄，否则 `{ ok:false, reason }`。 */
interface ModRequireResult {
    ok: boolean;
    reason?: string;
    id?: string;
    dir?: string;
    regName?: string;
    api?: any;
    url?: (rel: string) => string;
    base?: () => string;
    found?: any;
}

/** 插件注册进插槽的一项：形状由挖插槽一方决定，宿主统一校验 spec。 */
interface ModSlotSpec {
    id?: string;
    label?: string;
    title?: string;
    render?: (container: HTMLElement, ctx?: any) => any;
    onClick?: (ev: Event) => any;
    onOpen?: (el: HTMLElement) => void;
    onClose?: () => void;
    svg?: string;
    [key: string]: any;
}

/** `host.theme(...)` 的返回句柄。 */
interface ModThemeHandle {
    ok: boolean;
    id: string;
    use?: () => any;
    restore?: () => any;
}

/** `host.agentTools.register(...)` 的返回。 */
interface ModAgentToolHandle {
    ok: boolean;
    tool?: string;
    name?: string;
    reason?: string;
    unregister?: () => void;
}

/** 插件工厂收到的宿主接口。core 成员永远存在；带 `?` 的成员只在声明了对应能力组时出现。 */
interface ElainaHostApi {
    id: string;
    manifestId: string;
    version: string;
    pluginVersion: string;
    hostVersion: string;
    signal?: AbortSignal;
    service(name: string, api: any): () => void;
    assetUrl(rel: string): string;
    assetBase(): string;
    require(key: string): ModRequireResult;
    log(...args: any[]): void;
    warn(...args: any[]): void;
    error(...args: any[]): void;
    getConversation(): any;
    getMessages(): any[];
    getMessagesFor(conversationId: string): any[];
    listConversations(): Array<{ id: string; title: string; messageCount: number; updatedAt: string }>;
    activateConversation(conversationId: string): boolean;
    getUiMode(): { notes: boolean; diary: boolean };
    sendUserMessage(text: string, opts?: { imageDataUrl?: string; conversationId?: string }): boolean;
    renderText(text: string): string;
    speak(text: string, opts?: any): any;
    speechConfigured(): boolean;
    stopSpeech(): Promise<any>;
    dictate(action?: 'start' | 'stop' | 'toggle'): any;
    dictationConfigured(): boolean;
    dictationState(): string;
    generateProactiveMessage(text: string, opts?: { imageDataUrl?: string; maxTokens?: number; signal?: AbortSignal; conversationId?: string }): Promise<string>;
    appendProactiveMessage(text: string, opts?: { conversationId?: string }): boolean;
    alert(message: string, title?: string): void;
    confirm(message: string, title?: string): Promise<boolean>;
    storage: any;
    slot(name: string, spec: ModSlotSpec): any;
    slots(): string[];
    openSettings(targetId: string): boolean;
    hasSettings(targetId: string): boolean;
    injectStyle(href: string): any;
    setPromptHint(text: string): void;
    clearPromptHint(): void;
    on(event: string, handler: (detail?: any) => void): () => void;
    emit(event: string, detail?: any): void;
    has(capability: HostCapability): boolean;
    capabilities(): string[];
    grantedGroups(): string[];
    /* 以下为能力组成员：需在 manifest.capabilities 声明对应组，否则运行时为 undefined */
    openFolder?(sub?: string): Promise<{ ok: boolean; path?: string; message?: string }>;
    dragSort?(container: HTMLElement, onDone?: () => void): any;
    theme?(spec: { id: string; name?: string; dots?: any; vars?: Record<string, string> }): ModThemeHandle;
    unlock?(id: string, detail?: any): boolean;
    desktopWindow?: {
        available(): boolean;
        open(spec: { id: string; url: string; width?: number; height?: number }): boolean;
        close(id: string): boolean;
        focusMain(): boolean;
        onClosed(cb: (id: string) => void): () => void;
    };
    appUi?: { openAppSettings(): boolean };
    agentTools?: {
        register(spec: { name: string; desc: string; schema?: any; manual?: any }, exec: (args: any, ctx: any) => any): ModAgentToolHandle;
    };
}

/** 插件系统对外接口（window.ElainaMods）。 */
interface ElainaModsApi {
    migrateLegacyStorage(): void;
    service(name: string): any;
    register(id: string, factory: (host: ElainaHostApi) => any): void;
    find(key: string): { id: string; dir: string; regName: string; state: string; entry: any } | null;
    assetUrl(key: string, rel: string): string;
    loadAll(): Promise<any>;
    list(): Array<{
        id: string;
        dir: string;
        regName: string;
        name: string;
        version: string;
        description: string;
        state: string;
        error: string | null;
        enabled: boolean;
        hidden: boolean;
        after: string[];
        missingDeps: Array<{ id: string; reason: string }>;
        autoDisabled: boolean;
        riskyServerCaps: string[];
        faultCount: number;
    }>;
    setEnabled(id: string, on: boolean): Promise<boolean>;
    dependentsOf(id: string): Array<{ id: string; name: string }>;
    reload(freshIds?: string[]): Promise<any>;
    forget(id: string): void;
    isEnabled(id: string): boolean;
    isGloballyEnabled(): boolean;
    setGloballyEnabled(on: boolean): void;
    defineSlot(name: string, impl: any): () => void;
    renderItemSlot(name: string, container: HTMLElement, ctx: any): void;
    collectPromptHints(): string;
    emit(event: string, detail?: any): void;
    registerSettingsOpener(id: string, opener: { open: () => void; close: () => void }): void;
    unregisterSettingsOpener(id: string): void;
    closeModSettings(id: string): void;
    openModSettings(id: string): boolean;
    hasModSettings(id: string): boolean;
    settingsOpeners(): string[];
    markAppReady(detail?: { announcementPending?: boolean }): void;
    on(event: string, handler: (detail?: any) => void): () => void;
    hasListeners(event: string): boolean;
    slotNames(): string[];
    agentToolsOf(id: string): string[];
    guard(modId: string, where: string, fn: () => any, fallback?: any): any;
    guardAsync(modId: string, where: string, fn: () => any, fallback?: any): Promise<any>;
    faultCount(id: string): number;
    faultLimit: number;
}

interface Window {
    ElainaMods: ElainaModsApi;
}
