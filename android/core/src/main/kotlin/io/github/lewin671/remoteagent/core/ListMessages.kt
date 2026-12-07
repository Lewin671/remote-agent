package io.github.lewin671.remoteagent.core

fun listProjectName(key: String): MessageText = key.split("/").lastOrNull { it.isNotEmpty() }?.messageText()
    ?: UiMessages.projectsUnknown().messageText()
