# M21 demo episode notes

These synthetic notes demonstrate the Markdown notes source format: every H2
heading is an instruction and the body below it is the expected response. The
preamble before the first H2 is ignored. This file contains neutral technical
material only; it is a pipeline fixture, not curated Stage 3 data.

## Объясни, что такое контекстное окно модели

Контекстное окно — это максимальное число токенов, которое модель может учитывать за один запрос: системный текст, историю и новый ответ.

## Why should a dataset builder refuse symlinked sources?

A symlink can silently point a sanitizer at a different file than the one the operator reviewed, so refusing symlinks keeps the explicit-source rule honest.

## Что означает fail closed в проверке качества?

Fail closed означает, что при отсутствии или повреждении доказательств проверка считается проваленной, а не пройденной по умолчанию.

## Name two things that should never go into a training dataset

Credentials such as API keys, and private health records, should never be trained on; the builder drops them and records only the reason and a hash.

## Как проверить, что адаптер действительно обучен, а не пуст?

Нужно проверить, что файл адаптера не пуст, содержит ожидаемые целевые модули и что все тензоры имеют ненулевые значения после обучения.

## Explain the difference between journal state and model weights

Journal state is the durable record of what happened and what was decided; model weights are only a reversible skill and style layer and never the source of truth.

## Зачем фиксировать seed и версию Soup в манифесте запуска?

Фиксация seed и версии Soup делает запуск воспроизводимым и позволяет отличить изменение данных от изменения окружения.

## What is the purpose of a rollback pointer?

A rollback pointer selects the previous promoted adapter version so the operator can restore the last known good behaviour without deleting any version.

## Why keep the holdout rows at the end of the combined SFT file?

Soup splits the validation rows from the tail of the combined file, so placing the curated holdout at the end makes the training run evaluate exactly those rows.
