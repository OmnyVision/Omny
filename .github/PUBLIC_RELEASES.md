# Публичные сборки Omny

После успешного запуска Release для стабильного тега отдельный workflow Publish public binaries берёт последнюю стабильную версию [закрытого релиза](https://github.com/OmnyVision/Omny/releases/latest). Он публикует только восемь Docker-образов Linux amd64, исполняемый файл агента и SHA256SUMS.txt для этих девяти файлов. Архив развертывания, Helm, исходные тексты и приватные заметки не копируются. GitHub формирует архивы Source code из публичного репозитория.

## Настройка

1. В [настройках GitHub](https://github.com/settings/personal-access-tokens/new) создайте fine-grained token с ограниченным сроком действия. Владелец — OmnyVision. В Only select repositories укажите только Omny-Releases. Достаточно Contents с доступом Read and write и обязательного Metadata с доступом Read. Если нужна проверка организации, дождитесь одобрения.
2. В [секретах закрытого Omny](https://github.com/OmnyVision/Omny/settings/secrets/actions) добавьте `OMNY_RELEASES_TOKEN`. Не храните его в Omny-Releases или в лендинге. Для чтения закрытых файлов используется встроенный GITHUB_TOKEN.
3. После слияния в main откройте [Publish public binaries](https://github.com/OmnyVision/Omny/actions/workflows/public-release.yml) и выберите Run workflow → main. Укажите актуальный тег, например `v0.2.0`. Этот релиз уже опубликован вручную, поэтому при совпадении контрольных сумм сценарий только подтвердит результат. Новые стабильные теги запускают публикацию автоматически. Для ручного запуска из терминала после слияния можно использовать `gh workflow run public-release.yml -R OmnyVision/Omny --ref main -f tag=v0.2.0`.
4. Проверьте [последний публичный релиз](https://github.com/OmnyVision/Omny-Releases/releases/latest). При истечении срока токена замените секрет и повторите ручной запуск. При ошибке загрузки проверьте черновик. Повторный запуск проверяет опубликованные файлы и не заменяет их.

Для локальной проверки без записи в GitHub выполните `python3 .github/scripts/public_release.py --check` с установленным и авторизованным GitHub CLI. Для тестов без сети выполните `python3 .github/scripts/test_public_release.py`. При изменении состава образов проверяйте содержимое финальных слоёв до выпуска. Проверка имён и контрольных сумм сама по себе не обнаруживает секреты в образах.
