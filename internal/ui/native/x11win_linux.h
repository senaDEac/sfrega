#ifndef SFREGA_X11WIN_H
#define SFREGA_X11WIN_H

void sfrega_no_decorations(void);
void sfrega_geo_save(void);
void sfrega_geo_restore(void);
void sfrega_shade_toggle(int title_h);
void sfrega_shade_full(const char *name, int h);
int sfrega_shade_set(const char *name, int title_h, int full_h);
void sfrega_resize(const char *name, int w, int h);
void sfrega_resize_drag(const char *name, int w0, int h0, int minw, int minh);
void sfrega_resize_w_drag(const char *name, int w0, int h0, int minw);
int sfrega_ontop(const char *name, int on);
int sfrega_center(const char *name);
int sfrega_below(const char *name, const char *ref, int gap);
int sfrega_geo_get(const char *name, int *x, int *y, int *w, int *h);

#endif
