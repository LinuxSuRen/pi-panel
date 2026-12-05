#import <Foundation/Foundation.h>
#import <IOBluetooth/IOBluetooth.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

extern int goBluetoothCancelled(uintptr_t handle);
extern char *goBluetoothPrompt(uintptr_t handle, char *kind, char *passkey, unsigned short entered);

@interface PIPanelInquiry : NSObject <IOBluetoothDeviceInquiryDelegate>
@property BOOL started;
@property BOOL complete;
@property IOReturn result;
@end
@implementation PIPanelInquiry
- (void)deviceInquiryStarted:(IOBluetoothDeviceInquiry *)sender { self.started = YES; }
- (void)deviceInquiryComplete:(IOBluetoothDeviceInquiry *)sender error:(IOReturn)error aborted:(BOOL)aborted {
    self.result = error;
    self.complete = YES;
}
@end

int piClassicDiscover(uintptr_t handle, char **output) {
    @autoreleasepool {
        PIPanelInquiry *delegate = [[PIPanelInquiry new] autorelease];
        IOBluetoothDeviceInquiry *inquiry = [IOBluetoothDeviceInquiry inquiryWithDelegate:delegate];
        inquiry.inquiryLength = 12;
        inquiry.updateNewDeviceNames = YES;
        IOReturn result = [inquiry start];
        if (result != kIOReturnSuccess) return (int)result;
        NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:40];
        while (!delegate.complete && !goBluetoothCancelled(handle) && [deadline timeIntervalSinceNow] > 0) {
            [[NSRunLoop currentRunLoop] runUntilDate:[NSDate dateWithTimeIntervalSinceNow:0.1]];
        }
        if (goBluetoothCancelled(handle)) {
            [inquiry stop];
            return -1;
        }
        if (!delegate.complete) [inquiry stop];
        if (delegate.complete && delegate.result != kIOReturnSuccess) return (int)delegate.result;
        NSMutableArray *results = [NSMutableArray array];
        for (IOBluetoothDevice *device in [inquiry foundDevices]) {
            NSString *name = device.name;
            NSString *address = device.addressString;
            if (address) {
                [results addObject:@{@"name": name ?: @"", @"address": address,
                                     @"class": @(device.classOfDevice), @"paired": @([device isPaired])}];
            }
        }
        NSError *error = nil;
        NSData *data = [NSJSONSerialization dataWithJSONObject:results options:0 error:&error];
        if (!data) return -3;
        NSString *json = [[[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding] autorelease];
        *output = strdup(json.UTF8String);
        inquiry.delegate = nil;
        return *output ? 0 : -4;
    }
}

@interface PIPanelPairing : NSObject <IOBluetoothDevicePairDelegate>
@property uintptr_t handle;
@property BOOL complete;
@property IOReturn result;
@end
@implementation PIPanelPairing
- (void)devicePairingPINCodeRequest:(IOBluetoothDevicePair *)sender {
    char *value = goBluetoothPrompt(self.handle, "pin", "", 0);
    if (!value) {
        [sender stop];
        self.result = -1;
        self.complete = YES;
        return;
    }
    size_t length = strlen(value);
    if (length == 0 || length > 16) {
        free(value);
        [sender stop];
        self.result = -1;
        self.complete = YES;
        return;
    }
    BluetoothPINCode pin = {0};
    memcpy(pin.data, value, length);
    free(value);
    [sender replyPINCode:(ByteCount)length PINCode:&pin];
}
- (void)devicePairingUserConfirmationRequest:(IOBluetoothDevicePair *)sender numericValue:(BluetoothNumericValue)value {
    char code[7];
    snprintf(code, sizeof(code), "%06u", (unsigned)value);
    char *answer = goBluetoothPrompt(self.handle, "confirm", code, 0);
    BOOL accepted = answer && strcmp(answer, "accept") == 0;
    free(answer);
    [sender replyUserConfirmation:accepted];
}
- (void)devicePairingUserPasskeyNotification:(IOBluetoothDevicePair *)sender passkey:(BluetoothPasskey)value {
    char code[7];
    snprintf(code, sizeof(code), "%06u", (unsigned)value);
    char *answer = goBluetoothPrompt(self.handle, "display_passkey", code, 0);
    free(answer);
}
- (void)devicePairingFinished:(IOBluetoothDevicePair *)sender error:(IOReturn)error {
    self.result = error;
    self.complete = YES;
}
@end

int piClassicPair(uintptr_t handle, const char *address) {
    @autoreleasepool {
        NSString *addressString = [NSString stringWithUTF8String:address];
        IOBluetoothDevice *device = [IOBluetoothDevice deviceWithAddressString:addressString];
        if (!device) return -1;
        if ([device isPaired]) return 0;
        PIPanelPairing *delegate = [[PIPanelPairing new] autorelease];
        delegate.handle = handle;
        IOBluetoothDevicePair *pair = [IOBluetoothDevicePair pairWithDevice:device];
        pair.delegate = delegate;
        IOReturn result = [pair start];
        if (result != kIOReturnSuccess) return (int)result;
        while (!delegate.complete && !goBluetoothCancelled(handle)) {
            [[NSRunLoop currentRunLoop] runUntilDate:[NSDate dateWithTimeIntervalSinceNow:0.1]];
        }
        if (goBluetoothCancelled(handle)) {
            [pair stop];
            return -1;
        }
        pair.delegate = nil;
        return (int)delegate.result;
    }
}
