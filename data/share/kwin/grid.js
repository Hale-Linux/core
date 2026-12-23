// Put the windows of this screen into rows and columns, the one in use first.
(function () {
    const active = workspace.activeWindow;
    const screen = active ? active.output : workspace.activeScreen;
    const desktop = workspace.currentDesktop;
    const area = workspace.clientArea(KWin.PlacementArea, screen, desktop);
    const windows = workspace.stackingOrder.filter(w => w.normalWindow && !w.minimized && w.resizeable && w.output === screen
        && (w.onAllDesktops || w.desktops.indexOf(desktop) >= 0)).reverse().slice(0, 9);
    const columns = Math.ceil(Math.sqrt(windows.length));
    const rows = Math.ceil(windows.length / Math.max(columns, 1));
    windows.forEach((w, i) => {
        const row = Math.floor(i / columns);
        // The last row may have fewer windows; they share its whole width.
        const inRow = row === rows - 1 ? windows.length - row * columns : columns;
        const width = Math.floor(area.width / inRow), height = Math.floor(area.height / rows);
        w.fullScreen = false;
        w.setMaximize(false, false);
        w.tile = null;
        w.frameGeometry = {x: area.x + (i % columns) * width, y: area.y + row * height, width: width, height: height};
    });
})();
