package io.meown.api

import io.ktor.client.engine.HttpClientEngineFactory
import io.ktor.client.engine.darwin.Darwin

actual fun httpEngine(): HttpClientEngineFactory<*> = Darwin
