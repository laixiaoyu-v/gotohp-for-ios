#import <Foundation/Foundation.h>
#import <UIKit/UIKit.h>
#import <Photos/Photos.h>
#import <PhotosUI/PhotosUI.h>
#import <dispatch/dispatch.h>
#include <stdint.h>

// Implemented in photo_picker_ios.go (Go c-archive exports).
extern void GotoHPOnPhotosPicked(const char *json);
extern void GotoHPOnPhotoLibraryScanned(uint64_t scanID, const char *json);
extern int32_t GotoHPPhotoLibraryScanActive(uint64_t scanID);
extern void GotoHPOnPhotoData(uint64_t streamID, const void *bytes, size_t length);
extern void GotoHPOnPhotoDataDone(uint64_t streamID, const char *message);

static NSString *GotoHPPhotosJSON(NSDictionary *result) {
    NSData *data = [NSJSONSerialization dataWithJSONObject:result options:0 error:NULL];
    return data ? [[[NSString alloc] initWithData:data encoding:NSUTF8StringEncoding] autorelease] : nil;
}

static void GotoHPReportSelection(NSArray *assets, NSString *message) {
    GotoHPOnPhotosPicked(GotoHPPhotosJSON(@{ @"assets": assets, @"message": message }).UTF8String);
}

static NSDictionary *GotoHPDescribeResource(PHAssetResource *resource) {
    return @{ @"type": @(resource.type), @"filename": resource.originalFilename };
}

static NSDictionary *GotoHPDescribeAsset(PHAsset *asset) {
    PHAssetResourceType originalType = asset.mediaType == PHAssetMediaTypeVideo
        ? PHAssetResourceTypeVideo : PHAssetResourceTypePhoto;
    PHAssetResource *original = nil;
    PHAssetResource *pairedVideo = nil;

    // Photo, Video and PairedVideo are the original resources. AdjustmentBase
    // resources can represent the state before only the most recent edit.
    for (PHAssetResource *resource in [PHAssetResource assetResourcesForAsset:asset]) {
        if (!original && resource.type == originalType) {
            original = resource;
        }
        if (!pairedVideo && resource.type == PHAssetResourceTypePairedVideo) {
            pairedVideo = resource;
        }
    }
    BOOL isLive = (asset.mediaSubtypes & PHAssetMediaSubtypePhotoLive) != 0;
    if (!original.originalFilename.length || ((isLive || pairedVideo) && !pairedVideo.originalFilename.length)) {
        return nil;
    }

    NSDate *takenAt = asset.creationDate ?: asset.modificationDate ?: [NSDate date];
    NSMutableDictionary *item = [NSMutableDictionary dictionaryWithDictionary:@{
        @"id": asset.localIdentifier,
        @"takenAt": @((int64_t)(takenAt.timeIntervalSince1970 * 1000)),
        @"original": GotoHPDescribeResource(original),
    }];
    // An untouched asset may have no modification date yet. Keep that distinct
    // from an asset with a known edit date, even if the timestamps coincide.
    if (asset.modificationDate) {
        item[@"modifiedAt"] = @((int64_t)(asset.modificationDate.timeIntervalSince1970 * 1000000));
    }
    if (asset.creationDate) {
        item[@"createdAt"] = @((int64_t)(asset.creationDate.timeIntervalSince1970 * 1000000));
    }
    if (pairedVideo) {
        item[@"pairedVideo"] = GotoHPDescribeResource(pairedVideo);
    }
    return item;
}

static void GotoHPResolveSelection(NSArray<NSString *> *identifiers, NSUInteger selectionCount) {
    PHFetchResult<PHAsset *> *fetched = identifiers.count
        ? [PHAsset fetchAssetsWithLocalIdentifiers:identifiers options:nil] : nil;
    NSMutableArray *assets = [NSMutableArray arrayWithCapacity:fetched.count];
    for (PHAsset *asset in fetched) {
        NSDictionary *item = GotoHPDescribeAsset(asset);
        if (item) {
            [assets addObject:item];
        }
    }

    NSMutableArray<NSString *> *messages = [NSMutableArray array];
    NSUInteger inaccessible = selectionCount - fetched.count;
    if (inaccessible > 0) {
        [messages addObject:[NSString stringWithFormat:
            @"有 %lu 项无法访问。若只授权了部分照片，请在「设置 → gotohp → 照片」中允许访问这些项目后重选。",
            (unsigned long)inaccessible]];
    }
    NSUInteger missingResources = fetched.count - assets.count;
    if (missingResources > 0) {
        [messages addObject:[NSString stringWithFormat:@"有 %lu 项找不到完整的相册原件。",
            (unsigned long)missingResources]];
    }
    GotoHPReportSelection(assets, [messages componentsJoinedByString:@"\n"]);
}

@interface GotoHPPhotoPickerDelegate : NSObject <PHPickerViewControllerDelegate>
@end

@implementation GotoHPPhotoPickerDelegate

- (void)picker:(PHPickerViewController *)picker didFinishPicking:(NSArray<PHPickerResult *> *)results {
    NSUInteger count = results.count;
    NSMutableArray<NSString *> *identifiers = [NSMutableArray arrayWithCapacity:count];
    for (PHPickerResult *result in results) {
        if (result.assetIdentifier.length > 0) {
            [identifiers addObject:result.assetIdentifier];
        }
    }
    [picker dismissViewControllerAnimated:YES completion:^{
        if (count == 0) {
            return;
        }
        dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
            @autoreleasepool {
                GotoHPResolveSelection(identifiers, count);
            }
        });
    }];
}

@end

static void GotoHPPresentPicker(void) {
    UIWindow *window = nil;
    for (UIWindow *candidate in UIApplication.sharedApplication.windows) {
        if (candidate.isKeyWindow) {
            window = candidate;
            break;
        }
    }
    if (!window) {
        window = UIApplication.sharedApplication.windows.firstObject;
    }
    UIViewController *root = window.rootViewController;
    if (!root) {
        GotoHPReportSelection(@[], @"无法打开系统相册，请重试。");
        return;
    }
    while (root.presentedViewController) {
        root = root.presentedViewController;
    }
    if ([root isKindOfClass:[PHPickerViewController class]]) {
        return;
    }

    // Initializing with the library makes the selected asset identifiers available.
    PHPickerConfiguration *configuration = [[[PHPickerConfiguration alloc]
        initWithPhotoLibrary:[PHPhotoLibrary sharedPhotoLibrary]] autorelease];
    configuration.selectionLimit = 0;
    PHPickerViewController *picker = [[[PHPickerViewController alloc]
        initWithConfiguration:configuration] autorelease];
    static GotoHPPhotoPickerDelegate *delegate;
    if (!delegate) {
        delegate = [[GotoHPPhotoPickerDelegate alloc] init];
    }
    picker.delegate = delegate;
    [root presentViewController:picker animated:YES completion:nil];
}

void GotoHPPickPhotos(void) {
    // ReadWrite is the PhotoKit access level that allows reading originals.
    // The picker alone does not grant access to PHAssetResource data.
    [PHPhotoLibrary requestAuthorizationForAccessLevel:PHAccessLevelReadWrite
                                               handler:^(PHAuthorizationStatus status) {
        dispatch_async(dispatch_get_main_queue(), ^{
            if (status == PHAuthorizationStatusAuthorized || status == PHAuthorizationStatusLimited) {
                GotoHPPresentPicker();
            } else {
                GotoHPReportSelection(@[], @"请在「设置 → gotohp → 照片」允许访问，再重新选择。");
            }
        });
    }];
}

void GotoHPScanPhotoLibrary(uint64_t scanID) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (!GotoHPPhotoLibraryScanActive(scanID)) {
            return;
        }
        [PHPhotoLibrary requestAuthorizationForAccessLevel:PHAccessLevelReadWrite
                                                   handler:^(PHAuthorizationStatus status) {
            dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INITIATED, 0), ^{
                @autoreleasepool {
                    if (!GotoHPPhotoLibraryScanActive(scanID)) {
                        return;
                    }
                    BOOL limited = status == PHAuthorizationStatusLimited;
                    if (!limited && status != PHAuthorizationStatusAuthorized) {
                        GotoHPOnPhotoLibraryScanned(scanID, GotoHPPhotosJSON(@{
                            @"message": @"请在「设置 → gotohp → 照片」允许访问相册后再同步。"
                        }).UTF8String);
                        return;
                    }

                    PHFetchOptions *options = [[[PHFetchOptions alloc] init] autorelease];
                    options.predicate = [NSPredicate predicateWithFormat:@"mediaType IN %@",
                        @[@(PHAssetMediaTypeImage), @(PHAssetMediaTypeVideo)]];
                    PHFetchResult<PHAsset *> *fetched = [PHAsset fetchAssetsWithOptions:options];
                    NSMutableArray *assets = [NSMutableArray arrayWithCapacity:fetched.count];
                    for (PHAsset *asset in fetched) {
                        @autoreleasepool {
                            if (!GotoHPPhotoLibraryScanActive(scanID)) {
                                return;
                            }
                            NSDictionary *item = GotoHPDescribeAsset(asset);
                            if (item) {
                                [assets addObject:item];
                            }
                        }
                    }
                    GotoHPOnPhotoLibraryScanned(scanID, GotoHPPhotosJSON(@{
                        @"assets": assets, @"limited": @(limited), @"unavailable": @(fetched.count - assets.count)
                    }).UTF8String);
                }
            });
        }];
    });
}

int32_t GotoHPRequestPhotoData(const char *assetID, int32_t resourceType, const char *filename, uint64_t streamID) {
    @autoreleasepool {
        NSString *identifier = [NSString stringWithUTF8String:assetID];
        NSString *name = [NSString stringWithUTF8String:filename];
        PHAsset *asset = [PHAsset fetchAssetsWithLocalIdentifiers:@[identifier] options:nil].firstObject;
        if (asset) {
            for (PHAssetResource *resource in [PHAssetResource assetResourcesForAsset:asset]) {
                if (resource.type != (PHAssetResourceType)resourceType || ![resource.originalFilename isEqualToString:name]) {
                    continue;
                }
                PHAssetResourceRequestOptions *options = [[[PHAssetResourceRequestOptions alloc] init] autorelease];
                options.networkAccessAllowed = YES;
                return [[PHAssetResourceManager defaultManager] requestDataForAssetResource:resource
                                                                                   options:options
                                                                       dataReceivedHandler:^(NSData *data) {
                    if (data.length > 0) {
                        GotoHPOnPhotoData(streamID, data.bytes, data.length);
                    }
                } completionHandler:^(NSError *error) {
                    GotoHPOnPhotoDataDone(streamID, error.localizedDescription.UTF8String);
                }];
            }
        }
        GotoHPOnPhotoDataDone(streamID, "相册原件已无法访问，请检查照片权限后重新选择。");
        return PHInvalidAssetResourceDataRequestID;
    }
}

void GotoHPCancelPhotoData(int32_t requestID) {
    @autoreleasepool {
        [[PHAssetResourceManager defaultManager] cancelDataRequest:requestID];
    }
}
