package io.meown

import androidx.compose.ui.window.ComposeUIViewController
import platform.UIKit.UIViewController

/** The app's UI for the iOS shell in iosApp/. */
fun MainViewController(): UIViewController = ComposeUIViewController { App() }
