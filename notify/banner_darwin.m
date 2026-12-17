// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <QuartzCore/QuartzCore.h>

#include "banner_darwin.h"

@interface YPObserveIconView : NSView
@end

@implementation YPObserveIconView

- (BOOL)isFlipped {
	return YES;
}

- (void)drawRect:(NSRect)dirtyRect {
	(void)dirtyRect;
	NSRect b = self.bounds;

	// Draw the circular badge background.
	NSBezierPath *circle = [NSBezierPath bezierPathWithOvalInRect:NSInsetRect(b, 0.5, 0.5)];
	[[NSColor colorWithSRGBRed:0.937 green:0.965 blue:1.0 alpha:0.9] setFill];
	[circle fill];
	[[NSColor colorWithSRGBRed:0.859 green:0.918 blue:0.996 alpha:0.9] setStroke];
	circle.lineWidth = 1.0;
	[circle stroke];

	// Draw a single monitor bezel, neck, and base.
	NSColor *ink = [NSColor colorWithSRGBRed:0.118 green:0.161 blue:0.231 alpha:1.0];
	NSBezierPath *bezel = [NSBezierPath bezierPathWithRoundedRect:NSMakeRect(8, 9, 22, 15) xRadius:2.5 yRadius:2.5];
	[[NSColor whiteColor] setFill];
	[bezel fill];
	[ink setStroke];
	bezel.lineWidth = 1.8;
	[bezel stroke];

	[ink setFill];
	NSRectFill(NSMakeRect(17, 24, 4, 3));
	NSRectFill(NSMakeRect(13, 27, 12, 2));

	// Draw the live observation dot inside the monitor screen.
	NSBezierPath *dot = [NSBezierPath bezierPathWithOvalInRect:NSMakeRect(16, 13.5, 6, 6)];
	[[NSColor colorWithSRGBRed:0.145 green:0.388 blue:0.922 alpha:1.0] setFill];
	[dot fill];
}

@end

static NSPanel *gPanel;
static NSTextField *gTitleLabel;
static NSTextField *gMsgLabel;

static void runOnMain(void (^block)(void)) {
	if ([NSThread isMainThread]) {
		block();
	} else {
		dispatch_sync(dispatch_get_main_queue(), block);
	}
}

int darwinHasAppLoop(void) {
	return (NSApp != nil && [NSApp isRunning]) ? 1 : 0;
}

static void positionPanel(NSPanel *panel, CGFloat w, CGFloat h) {
	NSScreen *screen = [NSScreen mainScreen];
	if (screen == nil) {
		NSArray<NSScreen *> *screens = [NSScreen screens];
		if (screens.count > 0) {
			screen = screens[0];
		}
	}
	if (screen == nil) {
		return;
	}
	NSRect vf = screen.visibleFrame;
	CGFloat x = NSMidX(vf) - w/2.0;
	CGFloat y = NSMaxY(vf) - h - 10.0;
	[panel setFrame:NSMakeRect(x, y, w, h) display:YES];
}

static void layoutLabels(NSString *title, NSString *message) {
	const CGFloat textX = 62.0;
	const CGFloat textW = 254.0;
	gTitleLabel.stringValue = title;
	gMsgLabel.stringValue = message;
	if (message.length == 0) {
		gMsgLabel.hidden = YES;
		gTitleLabel.frame = NSMakeRect(textX, 20.0, textW, 20.0);
	} else {
		gMsgLabel.hidden = NO;
		gTitleLabel.frame = NSMakeRect(textX, 30.0, textW, 19.0);
		gMsgLabel.frame = NSMakeRect(textX, 11.0, textW, 17.0);
	}
}

void darwinSetPanel(const char *titleC, const char *messageC, int excludeFromCapture) {
	NSString *title = titleC ? [NSString stringWithUTF8String:titleC] : @"";
	NSString *message = messageC ? [NSString stringWithUTF8String:messageC] : @"";

	runOnMain(^{
		const CGFloat w = 330.0;
		const CGFloat h = 60.0;

		if (gPanel == nil) {
			NSPanel *panel = [[NSPanel alloc]
				initWithContentRect:NSMakeRect(0, 0, w, h)
				          styleMask:(NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel)
				            backing:NSBackingStoreBuffered
				              defer:NO];
			panel.level = NSStatusWindowLevel;
			panel.collectionBehavior =
				NSWindowCollectionBehaviorCanJoinAllSpaces |
				NSWindowCollectionBehaviorStationary |
				NSWindowCollectionBehaviorFullScreenAuxiliary |
				NSWindowCollectionBehaviorIgnoresCycle;
			panel.ignoresMouseEvents = YES;
			panel.hasShadow = YES;
			panel.opaque = NO;
			panel.backgroundColor = [NSColor clearColor];
			panel.hidesOnDeactivate = NO;
			panel.releasedWhenClosed = NO;

			NSVisualEffectView *bg = [[NSVisualEffectView alloc] initWithFrame:NSMakeRect(0, 0, w, h)];
			bg.material = NSVisualEffectMaterialPopover;
			bg.blendingMode = NSVisualEffectBlendingModeBehindWindow;
			bg.state = NSVisualEffectStateActive;
			bg.wantsLayer = YES;
			bg.layer.cornerRadius = 14.0;
			bg.layer.masksToBounds = YES;
			bg.layer.borderWidth = 1.0;
			bg.layer.borderColor = [[NSColor separatorColor] CGColor];

			YPObserveIconView *icon = [[YPObserveIconView alloc] initWithFrame:NSMakeRect(12, 11, 38, 38)];
			[bg addSubview:icon];

			NSTextField *titleLabel = [NSTextField labelWithString:@""];
			titleLabel.font = [NSFont systemFontOfSize:13.0 weight:NSFontWeightSemibold];
			titleLabel.textColor = [NSColor labelColor];
			titleLabel.lineBreakMode = NSLineBreakByTruncatingTail;
			[bg addSubview:titleLabel];

			NSTextField *msgLabel = [NSTextField labelWithString:@""];
			msgLabel.font = [NSFont systemFontOfSize:11.5 weight:NSFontWeightRegular];
			msgLabel.textColor = [NSColor secondaryLabelColor];
			msgLabel.lineBreakMode = NSLineBreakByTruncatingTail;
			[bg addSubview:msgLabel];

			panel.contentView = bg;

			gPanel = panel;
			gTitleLabel = titleLabel;
			gMsgLabel = msgLabel;
		}

		gPanel.sharingType = excludeFromCapture ? NSWindowSharingNone : NSWindowSharingReadOnly;
		layoutLabels(title, message);
		positionPanel(gPanel, w, h);
		[gPanel orderFrontRegardless];
	});
}

void darwinClosePanel(void) {
	if (!darwinHasAppLoop() && gPanel == nil) {
		return;
	}
	runOnMain(^{
		if (gPanel != nil) {
			[gPanel orderOut:nil];
			gPanel = nil;
			gTitleLabel = nil;
			gMsgLabel = nil;
		}
	});
}

int darwinPanelVisible(void) {
	__block int vis = 0;
	if (!darwinHasAppLoop()) {
		return 0;
	}
	runOnMain(^{
		vis = (gPanel != nil && gPanel.visible) ? 1 : 0;
	});
	return vis;
}

void darwinRunAppLoop(void) {
	@autoreleasepool {
		NSApplication *app = [NSApplication sharedApplication];
		[app setActivationPolicy:NSApplicationActivationPolicyAccessory];
		[app run];
	}
}

void darwinStopAppLoop(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		[NSApp stop:nil];
		NSEvent *ev = [NSEvent otherEventWithType:NSEventTypeApplicationDefined
		                                 location:NSZeroPoint
		                            modifierFlags:0
		                                timestamp:0
		                             windowNumber:0
		                                  context:nil
		                                  subtype:0
		                                    data1:0
		                                    data2:0];
		[NSApp postEvent:ev atStart:YES];
	});
}
