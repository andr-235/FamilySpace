/// <reference types="vite/client" />
/// <reference types="vite-plugin-pwa/client" />

// Публичные переменные сборки объявлены по официальной инструкции Vite:
// https://v7.vite.dev/guide/env-and-mode#intellisense-for-typescript
// Файл не содержит import, иначе дополнение ImportMetaEnv перестаёт работать.
//
// strictImportMetaEnv запрещает чтение необъявленных ключей import.meta.env,
// поэтому серверную переменную нельзя прочитать из клиентского кода даже по
// ошибке: типы Vite иначе разрешают любой ключ через index signature.
interface ViteTypeOptions {
  strictImportMetaEnv: unknown
}

interface ImportMetaEnv {
  readonly VITE_CORE_API_PREFIX?: string
  readonly VITE_CHAT_API_PREFIX?: string
}
