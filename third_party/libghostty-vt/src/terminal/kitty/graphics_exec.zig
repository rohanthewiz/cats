const std = @import("std");
const assert = @import("../../quirks.zig").inlineAssert;
const Allocator = std.mem.Allocator;

const Terminal = @import("../Terminal.zig");
const command = @import("graphics_command.zig");
const image = @import("graphics_image.zig");
const Command = command.Command;
const Response = command.Response;
const LoadingImage = image.LoadingImage;
const Image = image.Image;
const ImageStorage = @import("graphics_storage.zig").ImageStorage;

const log = std.log.scoped(.kitty_gfx);

/// Execute a Kitty graphics command against the given terminal. This
/// will never fail, but the response may indicate an error and the
/// terminal state may not be updated to reflect the command. This will
/// never put the terminal in an unrecoverable state, however.
///
/// The allocator must be the same allocator that was used to build
/// the command.
pub fn execute(
    alloc: Allocator,
    terminal: *Terminal,
    cmd: *const Command,
) ?Response {
    // If storage is disabled then we disable the full protocol. This means
    // we don't even respond to queries so the terminal completely acts as
    // if this feature is not supported.
    if (!terminal.screens.active.kitty_images.enabled()) {
        log.debug("kitty graphics requested but disabled", .{});
        return null;
    }

    log.debug("executing kitty graphics command: quiet={} control={}", .{
        cmd.quiet,
        cmd.control,
    });

    // The quiet settings used to control the response. We have to make this
    // a var because in certain special cases (namely chunked transmissions)
    // this can change.
    var quiet = cmd.quiet;

    const resp_: ?Response = switch (cmd.control) {
        .query => query(alloc, terminal, cmd),
        .display => display(alloc, terminal, cmd),
        .delete => delete(alloc, terminal, cmd),

        .transmit, .transmit_and_display => resp: {
            // If we're transmitting, then our `q` setting value is complicated.
            // The `q` setting inherits the value from the starting command
            // unless `q` is set >= 1 on this command. If it is, then we save
            // that as the new `q` setting.
            const storage = &terminal.screens.active.kitty_images;
            if (storage.loading) |loading| switch (cmd.quiet) {
                // q=0 we use whatever the start command value is
                .no => quiet = loading.quiet,

                // q>=1 we use the new value, but we should already be set to it
                inline .ok, .failures => |tag| {
                    assert(quiet == tag);
                    loading.quiet = tag;
                },
            };

            break :resp transmit(alloc, terminal, cmd);
        },

        .transmit_animation_frame,
        .control_animation,
        .compose_animation,
        => .{ .message = "ERROR: unimplemented action" },
    };

    // Handle the quiet settings
    if (resp_) |resp| {
        if (!resp.ok()) {
            log.warn("erroneous kitty graphics response: {s}", .{resp.message});
        }

        return switch (quiet) {
            .no => if (resp.empty()) null else resp,
            .ok => if (resp.ok()) null else resp,
            .failures => null,
        };
    }

    return null;
}
/// Execute a "query" command.
///
/// This command is used to attempt to load an image and respond with
/// success/error but does not persist any of the command to the terminal
/// state.
fn query(
    alloc: Allocator,
    terminal: *const Terminal,
    cmd: *const Command,
) Response {
    const t = cmd.control.query;

    // Query requires image ID. We can't actually send a response without
    // an image ID either but we return an error and this will be logged
    // downstream.
    if (t.image_id == 0) {
        return .{ .message = "EINVAL: image ID required" };
    }

    // Build a partial response to start
    var result: Response = .{
        .id = t.image_id,
        .image_number = t.image_number,
        .placement_id = t.placement_id,
    };

    // Attempt to load the image. If we cannot, then set an appropriate error.
    const storage = &terminal.screens.active.kitty_images;
    var loading = LoadingImage.init(alloc, cmd, storage.loadingLimits()) catch |err| {
        encodeError(&result, err);
        return result;
    };
    loading.deinit(alloc);

    return result;
}

/// Transmit image data.
///
/// This loads the image, validates it, and puts it into the terminal
/// screen storage. It does not display the image.
fn transmit(
    alloc: Allocator,
    terminal: *Terminal,
    cmd: *const Command,
) Response {
    const t = cmd.transmission().?;
    var result: Response = .{
        .id = t.image_id,
        .image_number = t.image_number,
        .placement_id = t.placement_id,
    };
    if (t.image_id > 0 and t.image_number > 0) {
        return .{ .message = "EINVAL: image ID and number are mutually exclusive" };
    }

    // (cats) Only the first chunk of an upload names the image, so an error
    // on a later one, where most show up, has to take the name from there.
    // A response without one is never sent, and the program would wait for it.
    if (terminal.screens.active.kitty_images.loading) |loading| {
        if (result.id == 0 and result.image_number == 0 and !loading.image.implicit_id) {
            result.id = loading.image.id;
            result.image_number = loading.image.number;
            if (loading.display) |d| result.placement_id = d.placement_id;
        }
    }

    const load = loadAndAddImage(alloc, terminal, cmd) catch |err| {
        encodeError(&result, err);
        return result;
    };
    errdefer load.image.deinit(alloc);

    // If we're also displaying, then do that now. This function does
    // both transmit and transmit and display. The display might also be
    // deferred if it is multi-chunk.
    if (load.display) |d| {
        assert(!load.more);
        var d_copy = d;
        d_copy.image_id = load.image.id;
        result = display(alloc, terminal, &.{
            .control = .{ .display = d_copy },
            .quiet = cmd.quiet,
        });
    }

    // If there are more chunks expected we do not respond.
    if (load.more) return .{};

    // If the loaded image was assigned its ID automatically, not based
    // on a number or explicitly specified ID, then we don't respond.
    if (load.image.implicit_id) return .{};

    // After the image is added, set the ID in case it changed.
    // The resulting image number and placement ID never change.
    result.id = load.image.id;

    return result;
}

/// Display a previously transmitted image.
fn display(
    alloc: Allocator,
    terminal: *Terminal,
    cmd: *const Command,
) Response {
    const d = cmd.display().?;

    // Display requires image ID or number.
    if (d.image_id == 0 and d.image_number == 0) {
        return .{ .message = "EINVAL: image ID or number required" };
    }

    // Build up our response
    var result: Response = .{
        .id = d.image_id,
        .image_number = d.image_number,
        .placement_id = d.placement_id,
    };

    // Verify the requested image exists if we have an ID
    const storage = &terminal.screens.active.kitty_images;

    // (cats) Before the lookup, because it can evict the image.
    storage.makePlacementRoom(alloc, terminal.screens.active) catch |err| {
        encodeError(&result, err);
        return result;
    };
    const img_: ?Image = if (d.image_id != 0)
        storage.imageById(d.image_id)
    else
        storage.imageByNumber(d.image_number);
    const img = img_ orelse {
        result.message = "ENOENT: image not found";
        return result;
    };

    // Make sure our response has the image id in case we looked up by number
    result.id = img.id;

    // Location where the placement will go.
    const location: ImageStorage.Placement.Location = location: {
        // Virtual placements are not tracked
        if (d.virtual_placement) {
            if (d.parent_id > 0) {
                result.message = "EINVAL: virtual placement cannot refer to a parent";
                return result;
            }

            break :location .{ .virtual = {} };
        }

        // Track a new pin for our cursor. The cursor is always tracked but we
        // don't want this one to move with the cursor.
        //
        // (cats) Nor to inherit its garbage flag. A reset (ESC c) sets that on
        // every tracked pin, the cursor's included, and nothing clears it. The
        // cursor doesn't care, but a placement so marked counts as scrolled
        // out of the buffer, and no image would show again in that terminal.
        var at = terminal.screens.active.cursor.page_pin.*;
        at.garbage = false;
        const pin = terminal.screens.active.pages.trackPin(at) catch |err| {
            log.warn("failed to create pin for Kitty graphics err={}", .{err});
            result.message = "EINVAL: failed to prepare terminal state";
            return result;
        };
        break :location .{ .pin = pin };
    };

    // (cats) A placement sent again under its id is moved, not added.
    if (result.placement_id != 0) storage.removePlacement(
        terminal.screens.active,
        img.id,
        result.placement_id,
    );

    // Add the placement
    //
    // (cats) Every size is clamped here, where it comes in from the program.
    // They are multiplied together later, in a build that does not check for
    // overflow. The image's own size is the most a source rect can cover.
    const max_cells = ImageStorage.max_cells;
    const p: ImageStorage.Placement = .{
        .location = location,
        .x_offset = @min(d.x_offset, max_cells),
        .y_offset = @min(d.y_offset, max_cells),
        .source_x = @min(d.x, img.width),
        .source_y = @min(d.y, img.height),
        .source_width = @min(d.width, img.width),
        .source_height = @min(d.height, img.height),
        .columns = @min(d.columns, max_cells),
        .rows = @min(d.rows, max_cells),
        .z = d.z,
    };
    storage.addPlacement(
        alloc,
        img.id,
        result.placement_id,
        p,
    ) catch |err| {
        p.deinit(terminal.screens.active);
        encodeError(&result, err);
        return result;
    };

    // Apply cursor movement setting. This only applies to pin placements.
    switch (p.location) {
        .virtual => {},
        .pin => |pin| switch (d.cursor_movement) {
            .none => {},
            .after => {
                // We use terminal.index to properly handle scroll regions.
                //
                // (cats) Clamped as well: a height worked out from the aspect
                // ratio can be far more than any the program could ask for,
                // and this is a loop over it.
                const size = p.gridSize(img, terminal);
                for (0..@min(size.rows, max_cells)) |_| terminal.index() catch |err| {
                    log.warn("failed to move cursor: {}", .{err});
                    break;
                };

                terminal.setCursorPos(
                    terminal.screens.active.cursor.y,
                    pin.x + size.cols + 1,
                );
            },
        },
    }

    return result;
}

/// Display a previously transmitted image.
fn delete(
    alloc: Allocator,
    terminal: *Terminal,
    cmd: *const Command,
) Response {
    const storage = &terminal.screens.active.kitty_images;

    // (cats) The spec: "If an image is being loaded in chunks and the upload
    // is not complete when any delete command is received, the partial
    // upload must be aborted." It is also the only way out for a terminal
    // whose program died mid-upload, since the next image would be read as
    // the rest of that one.
    if (storage.loading) |loading| {
        loading.destroy(alloc);
        storage.loading = null;
    }

    storage.delete(alloc, terminal, cmd.control.delete);

    // Delete never responds on success
    return .{};
}

fn loadAndAddImage(
    alloc: Allocator,
    terminal: *Terminal,
    cmd: *const Command,
) !struct {
    image: Image,
    more: bool = false,
    display: ?command.Display = null,
} {
    const t = cmd.transmission().?;
    const storage = &terminal.screens.active.kitty_images;

    // Determine our image. This also handles chunking and early exit.
    var loading: LoadingImage = if (storage.loading) |loading| loading: {
        // Note: we do NOT want to call "cmd.toOwnedData" here because
        // we're _copying_ the data. We want the command data to be freed.
        loading.addData(alloc, cmd.data) catch |err| {
            // (cats) Give the upload up. Left in place it would take every
            // later image for another chunk of itself, and fail that too.
            loading.destroy(alloc);
            storage.loading = null;
            return err;
        };

        // If we have more then we're done
        if (t.more_chunks) return .{ .image = loading.image, .more = true };

        // We have no more chunks. We're going to be completing the
        // image so we want to destroy the pointer to the loading
        // image and copy it out.
        defer {
            alloc.destroy(loading);
            storage.loading = null;
        }

        break :loading loading.*;
    } else try .init(alloc, cmd, storage.loadingLimits());

    // We only want to deinit on error. If we're chunking, then we don't
    // want to deinit at all. If we're not chunking, then we'll deinit
    // after we've copied the image out.
    errdefer loading.deinit(alloc);

    // If the image has no ID, we assign one
    if (loading.image.id == 0) {
        loading.image.id = storage.next_image_id;
        storage.next_image_id +%= 1;

        // If the image also has no number then its auto-ID is "implicit".
        // See the doc comment on the Image.implicit_id field for more detail.
        if (loading.image.number == 0) loading.image.implicit_id = true;
    }

    // If this is chunked, this is the beginning of a new chunked transmission.
    // (We checked for an in-progress chunk above.)
    if (t.more_chunks) {
        // We allocate the pointer on the heap because its rare and we
        // don't want to always pay the memory cost to keep it around.
        const loading_ptr = try alloc.create(LoadingImage);
        errdefer alloc.destroy(loading_ptr);
        loading_ptr.* = loading;
        storage.loading = loading_ptr;
        return .{ .image = loading.image, .more = true };
    }

    // Dump the image data before it is decompressed
    // loading.debugDump() catch unreachable;

    // Validate and store our image
    var img = try loading.complete(alloc);
    errdefer img.deinit(alloc);
    try storage.makeImageRoom(alloc, terminal.screens.active, img.id, img.data.len);
    try storage.addImage(alloc, img);

    // Get our display settings
    const display_ = loading.display;

    // Ensure we deinit the loading state because we're done. The image
    // won't be deinit because of "complete" above.
    loading.deinit(alloc);

    return .{ .image = img, .display = display_ };
}

const EncodeableError = Image.Error || Allocator.Error;

/// Encode an error code into a message for a response.
fn encodeError(r: *Response, err: EncodeableError) void {
    switch (err) {
        error.OutOfMemory => r.message = "ENOMEM: out of memory",
        error.InternalError => r.message = "EINVAL: internal error",
        error.InvalidData => r.message = "EINVAL: invalid data",
        error.DecompressionFailed => r.message = "EINVAL: decompression failed",
        error.FilePathTooLong => r.message = "EINVAL: file path too long",
        error.TemporaryFileNotInTempDir => r.message = "EINVAL: temporary file not in temp dir",
        error.TemporaryFileNotNamedCorrectly => r.message = "EINVAL: temporary file not named correctly",
        error.UnsupportedFormat => r.message = "EINVAL: unsupported format",
        error.UnsupportedMedium => r.message = "EINVAL: unsupported medium",
        error.UnsupportedDepth => r.message = "EINVAL: unsupported pixel depth",
        error.DimensionsRequired => r.message = "EINVAL: dimensions required",
        error.DimensionsTooLarge => r.message = "EINVAL: dimensions too large",
    }
}

test "kittygfx more chunks with q=1" {
    const testing = std.testing;
    const alloc = testing.allocator;

    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);

    // Initial chunk has q=1
    {
        const cmd = try command.Parser.parseString(
            alloc,
            "a=T,f=24,t=d,i=1,s=1,v=2,c=10,r=1,m=1,q=1;////",
        );
        defer cmd.deinit(alloc);
        const resp = execute(alloc, &t, &cmd);
        try testing.expect(resp == null);
    }

    // Subsequent chunk has no q but should respect initial
    {
        const cmd = try command.Parser.parseString(
            alloc,
            "m=0;////",
        );
        defer cmd.deinit(alloc);
        const resp = execute(alloc, &t, &cmd);
        try testing.expect(resp == null);
    }
}

test "kittygfx more chunks with q=0" {
    const testing = std.testing;
    const alloc = testing.allocator;

    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);

    // Initial chunk has q=0
    {
        const cmd = try command.Parser.parseString(
            alloc,
            "a=t,f=24,t=d,s=1,v=2,c=10,r=1,m=1,i=1,q=0;////",
        );
        defer cmd.deinit(alloc);
        const resp = execute(alloc, &t, &cmd);
        try testing.expect(resp == null);
    }

    // Subsequent chunk has no q so should respond OK
    {
        const cmd = try command.Parser.parseString(
            alloc,
            "m=0;////",
        );
        defer cmd.deinit(alloc);
        const resp = execute(alloc, &t, &cmd).?;
        try testing.expect(resp.ok());
    }
}

test "kittygfx more chunks with chunk increasing q" {
    const testing = std.testing;
    const alloc = testing.allocator;

    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);

    // Initial chunk has q=0
    {
        const cmd = try command.Parser.parseString(
            alloc,
            "a=t,f=24,t=d,s=1,v=2,c=10,r=1,m=1,i=1,q=0;////",
        );
        defer cmd.deinit(alloc);
        const resp = execute(alloc, &t, &cmd);
        try testing.expect(resp == null);
    }

    // Subsequent chunk sets q=1 so should not respond
    {
        const cmd = try command.Parser.parseString(
            alloc,
            "m=0,q=1;////",
        );
        defer cmd.deinit(alloc);
        const resp = execute(alloc, &t, &cmd);
        try testing.expect(resp == null);
    }
}

test "kittygfx default format is rgba" {
    const testing = std.testing;
    const alloc = testing.allocator;

    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);

    const cmd = try command.Parser.parseString(
        alloc,
        "a=t,t=d,i=1,s=1,v=2,c=10,r=1;///////////",
    );
    defer cmd.deinit(alloc);
    const resp = execute(alloc, &t, &cmd).?;
    try testing.expect(resp.ok());

    const storage = &t.screens.active.kitty_images;
    const img = storage.imageById(1).?;
    try testing.expectEqual(command.Transmission.Format.rgba, img.format);
}

test "kittygfx test valid u32 (expect invalid image ID)" {
    const testing = std.testing;
    const alloc = testing.allocator;

    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);

    const cmd = try command.Parser.parseString(
        alloc,
        "a=p,i=4294967295",
    );
    defer cmd.deinit(alloc);
    const resp = execute(alloc, &t, &cmd).?;
    try testing.expect(!resp.ok());
    try testing.expectEqual(resp.message, "ENOENT: image not found");
}

test "kittygfx test valid i32 (expect invalid image ID)" {
    const testing = std.testing;
    const alloc = testing.allocator;

    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);

    const cmd = try command.Parser.parseString(
        alloc,
        "a=p,i=1,z=-2147483648",
    );
    defer cmd.deinit(alloc);
    const resp = execute(alloc, &t, &cmd).?;
    try testing.expect(!resp.ok());
    try testing.expectEqual(resp.message, "ENOENT: image not found");
}

test "kittygfx no response with no image ID or number" {
    const testing = std.testing;
    const alloc = testing.allocator;

    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);

    {
        const cmd = try command.Parser.parseString(
            alloc,
            "a=t,f=24,t=d,s=1,v=2,c=10,r=1,i=0,I=0;////////",
        );
        defer cmd.deinit(alloc);
        const resp = execute(alloc, &t, &cmd);
        try testing.expect(resp == null);
    }
}

test "kittygfx no response with no image ID or number load and display" {
    const testing = std.testing;
    const alloc = testing.allocator;

    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);

    {
        const cmd = try command.Parser.parseString(
            alloc,
            "a=T,f=24,t=d,s=1,v=2,c=10,r=1,i=0,I=0;////////",
        );
        defer cmd.deinit(alloc);
        const resp = execute(alloc, &t, &cmd);
        try testing.expect(resp == null);
    }
}

// (cats) Tests for the changes marked "(cats)" above and in the storage.

fn testExec(t: *Terminal, s: []const u8) !?Response {
    const alloc = std.testing.allocator;
    const cmd = try command.Parser.parseString(alloc, s);
    defer cmd.deinit(alloc);
    return execute(alloc, t, &cmd);
}

test "kittygfx image sent again under its id replaces the old one" {
    const testing = std.testing;
    const alloc = testing.allocator;
    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);
    const storage = &t.screens.active.kitty_images;
    const tracked = t.screens.active.pages.countTrackedPins();

    try testing.expect((try testExec(&t, "a=T,f=24,i=1,s=1,v=1,c=1,r=1;////")).?.ok());
    const first = storage.imageById(1).?.generation;
    try testing.expect((try testExec(&t, "a=T,f=24,i=1,s=1,v=1,c=1,r=1;AAAA")).?.ok());

    // One placement, one pin, and a generation that says the pixels changed.
    try testing.expectEqual(1, storage.placements.count());
    try testing.expectEqual(tracked + 1, t.screens.active.pages.countTrackedPins());
    try testing.expect(storage.imageById(1).?.generation > first);

    // A placement moved under its id does not leave its pin behind either.
    _ = try testExec(&t, "a=p,i=1,p=7,c=1,r=1");
    _ = try testExec(&t, "a=p,i=1,p=7,c=1,r=1");
    try testing.expectEqual(2, storage.placements.count());
    try testing.expectEqual(tracked + 2, t.screens.active.pages.countTrackedPins());
}

test "kittygfx upload is bounded by the storage limit and can fail" {
    const testing = std.testing;
    const alloc = testing.allocator;
    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);
    const storage = &t.screens.active.kitty_images;
    try storage.setLimit(alloc, t.screens.active, 6);

    // The second chunk goes over. The error names the image, though the chunk
    // that caused it does not, and the upload is given up.
    try testing.expect(try testExec(&t, "a=t,f=24,i=1,s=3,v=1,m=1;////") == null);
    const resp = (try testExec(&t, "m=1;////////")).?;
    try testing.expect(!resp.ok());
    try testing.expectEqual(1, resp.id);
    try testing.expect(storage.loading == null);

    // So the next image is an image, not another chunk.
    try testing.expect((try testExec(&t, "a=t,f=24,i=2,s=1,v=1;////")).?.ok());
}

test "kittygfx upload error without an id stays silent" {
    const testing = std.testing;
    const alloc = testing.allocator;
    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);
    try testing.expect(try testExec(&t, "a=t,f=24,s=9,v=9,m=1;////") == null);
    try testing.expect(try testExec(&t, "m=0;////") == null);
}

test "kittygfx delete aborts an upload" {
    const testing = std.testing;
    const alloc = testing.allocator;
    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);
    _ = try testExec(&t, "a=t,f=24,i=1,s=2,v=1,m=1;////");
    _ = try testExec(&t, "a=d");
    try testing.expect(t.screens.active.kitty_images.loading == null);
    try testing.expect((try testExec(&t, "a=t,f=24,i=2,s=1,v=1;////")).?.ok());
}

test "kittygfx placement sizes are clamped" {
    const testing = std.testing;
    const alloc = testing.allocator;
    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);
    t.width_px = 5 * 8;
    t.height_px = 5 * 16;
    const storage = &t.screens.active.kitty_images;

    // Unclamped, the first moves the cursor down four billion times, and the
    // second overflows working out the height from a one pixel wide source.
    _ = try testExec(&t, "a=T,f=24,i=1,p=1,s=1,v=1,c=4294967295,r=4294967295,X=4294967295;////");
    _ = try testExec(&t, "a=T,f=24,i=2,p=1,s=1,v=2,w=1,h=4294967295,c=4294967295;////////");
    var it = storage.placements.valueIterator();
    while (it.next()) |p| {
        try testing.expect(p.columns <= ImageStorage.max_cells);
        try testing.expect(p.rows <= ImageStorage.max_cells);
        try testing.expect(p.x_offset <= ImageStorage.max_cells);
        try testing.expect(p.source_height <= 2);
    }
}

test "kittygfx count of images and placements is bounded" {
    const testing = std.testing;
    const alloc = testing.allocator;
    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);
    const storage = &t.screens.active.kitty_images;
    const tracked = t.screens.active.pages.countTrackedPins();

    // Images without an id, each placed once: the oldest go, pins and all.
    for (0..ImageStorage.max_count + 10) |_| {
        _ = try testExec(&t, "a=T,f=24,s=1,v=1,c=1,r=1,C=1;////");
    }
    try testing.expectEqual(ImageStorage.max_count, storage.images.count());
    try testing.expectEqual(ImageStorage.max_count, storage.placements.count());
    try testing.expectEqual(
        tracked + ImageStorage.max_count,
        t.screens.active.pages.countTrackedPins(),
    );
}

test "kittygfx reset keeps the limits" {
    const testing = std.testing;
    const alloc = testing.allocator;
    var t = try Terminal.init(alloc, .{ .rows = 5, .cols = 5 });
    defer t.deinit(alloc);
    try t.screens.active.kitty_images.setLimit(alloc, t.screens.active, 1234);
    t.fullReset();
    try testing.expectEqual(1234, t.screens.active.kitty_images.total_limit);

    // And a placement made after it is where the cursor is, not garbage.
    try testing.expect((try testExec(&t, "a=T,f=24,i=1,s=1,v=1,c=1,r=1;////")).?.ok());
    var it = t.screens.active.kitty_images.placements.valueIterator();
    try testing.expect(!it.next().?.location.pin.garbage);
}
