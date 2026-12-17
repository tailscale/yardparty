// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

int darwinHasAppLoop(void);
void darwinSetPanel(const char *title, const char *message, int excludeFromCapture);
void darwinClosePanel(void);
int darwinPanelVisible(void);
void darwinRunAppLoop(void);
void darwinStopAppLoop(void);
